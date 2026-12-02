<script setup lang="ts">
import { onUnmounted, ref } from 'vue'
import { api } from '../api/client'
import type { Attempt, Page, Submission } from '../api/types'
import TermButton from './termui/TermButton.vue'

const props = defineProps<{ items: Submission[]; manager?: boolean }>()
const dialog = ref<HTMLDialogElement>()
const selected = ref<Submission>()
const tab = ref('code')
const attempts = ref<Attempt[]>([])
const source = ref<string>()
const error = ref('')
const busy = ref(false)
let stream: EventSource | undefined
let generation = 0

async function refresh() {
  if (!selected.value) return
  const current = generation
  const page = await api<Page<Attempt>>(`/submissions/${selected.value.id}/attempts`)
  if (current !== generation) return
  attempts.value = page.items
  if (tab.value === 'protocol' && page.items[0]) tab.value = page.items[0].id
}

function stop() {
  generation++
  stream?.close()
}

async function open(item: Submission, section: string) {
  stop()
  const current = generation
  selected.value = item
  tab.value = section
  attempts.value = []
  source.value = undefined
  error.value = ''
  busy.value = false
  dialog.value?.showModal()
  stream = new EventSource(`/api/v1/submissions/${item.id}/events`)
  stream.addEventListener('submission', event => {
    if (current !== generation) return
    attempts.value = JSON.parse(event.data) as Attempt[]
    if (tab.value === 'protocol' && attempts.value[0]) tab.value = attempts.value[0].id
  })
  try { await refresh() } catch (cause) { if (current === generation) error.value = (cause as Error).message }
  if (section === 'code' && current === generation) await viewCode()
}

async function viewCode() {
  tab.value = 'code'
  if (source.value !== undefined || !selected.value) return
  const current = generation
  error.value = ''
  try {
    const response = await fetch(`/api/v1/submissions/${selected.value.id}/source`, { cache: 'no-store' })
    if (!response.ok) throw new Error(`Source is unavailable (${response.status})`)
    const text = await response.text()
    if (current === generation) source.value = text
  } catch (cause) { if (current === generation) error.value = (cause as Error).message }
}

async function action(attempt?: Attempt) {
  if (!selected.value || busy.value) return
  const current = generation
  const path = `/submissions/${selected.value.id}`
  busy.value = true
  error.value = ''
  try {
    if (attempt) await api(`${path}/attempts/${attempt.id}/cancel`, { method: 'POST' })
    else await api(`${path}/rejudge`, { method: 'POST' })
    if (current === generation) {
      await refresh()
      if (!attempt && current === generation) tab.value = attempts.value[0]?.id ?? 'protocol'
    }
  } catch (cause) { if (current === generation) error.value = (cause as Error).message }
  finally { if (current === generation) busy.value = false }
}

onUnmounted(stop)
</script>

<template>
  <div v-for="item in props.items" :key="item.id" class="submission-row" :class="item.submission_state">
    <div class="submission-description"><strong>{{ item.task_title ?? item.language }}</strong><span v-if="item.task_title">{{ item.language }}</span><span v-if="manager && item.participant">{{ item.participant }}</span><span>{{ new Date(item.submitted_at).toLocaleString() }}</span></div>
    <div class="submission-actions">
      <TermButton title="View code" aria-label="View code" @click="open(item, 'code')"><span aria-hidden="true">&lt;/&gt;</span></TermButton>
      <TermButton title="View protocol" aria-label="View protocol" @click="open(item, 'protocol')"><span aria-hidden="true">▤</span></TermButton>
    </div>
  </div>
  <p v-if="!items.length" class="muted">No submissions.</p>
  <dialog ref="dialog" aria-label="Submission details" @close="stop">
    <div class="dialog-heading"><h2>Submission</h2><TermButton @click="dialog?.close()">Close</TermButton></div>
    <div class="tab-row" aria-label="Submission sections">
      <button :class="{ selected: tab === 'code' }" @click="viewCode">Code</button>
      <button v-if="!attempts.length" :class="{ selected: tab === 'protocol' }" @click="tab = 'protocol'">Protocol</button>
      <button v-for="attempt in attempts" :key="attempt.id" :class="{ selected: tab === attempt.id }" @click="tab = attempt.id">Protocol #{{ attempt.attempt_number }}</button>
    </div>
    <p v-if="error" class="notice" role="alert">{{ error }}</p>
    <template v-if="tab === 'code' && selected">
      <pre v-if="source !== undefined"><code>{{ source }}</code></pre>
      <p v-else-if="!error" role="status">Loading source…</p>
      <a :href="`/api/v1/submissions/${selected.id}/source`" download="source.txt">Download source</a>
    </template>
    <p v-if="tab === 'protocol' && !error" role="status">Loading protocol…</p>
    <template v-for="attempt in attempts" :key="attempt.id">
      <section v-if="tab === attempt.id">
        <p>{{ attempt.cancel_pending ? 'Cancellation requested' : (attempt.phase ?? attempt.status) }} {{ attempt.active_tests?.join(', ') }}</p>
        <p v-if="attempt.verdict" :class="attempt.verdict === 'accepted' ? 'passed' : 'failed'">{{ attempt.verdict }} <span v-if="attempt.base_score != null">· {{ attempt.base_score }}</span></p>
        <dl v-if="attempt.protocol">
          <dt>Judged revision</dt><dd>{{ attempt.protocol.problem_revision_id }}</dd>
          <dt>Started</dt><dd>{{ attempt.protocol.started_at ? new Date(attempt.protocol.started_at).toLocaleString() : '—' }}</dd>
          <dt>Finished</dt><dd>{{ attempt.protocol.finished_at ? new Date(attempt.protocol.finished_at).toLocaleString() : '—' }}</dd>
        </dl>
        <ul v-if="attempt.tests?.length">
          <li v-for="test in attempt.tests" :key="test.test_id" :class="test.verdict === 'accepted' ? 'passed' : 'failed'">
            {{ test.test_id }} · {{ test.verdict }} <span v-if="test.score != null">· {{ test.score }}</span>
            <pre v-if="test.checker_metadata && Object.keys(test.checker_metadata).length">{{ JSON.stringify(test.checker_metadata, null, 2) }}</pre>
          </li>
        </ul>
        <ul v-if="attempt.protocol?.groups?.length" aria-label="Subgroup scores"><li v-for="group in attempt.protocol.groups" :key="group.subgroup_id">{{ group.subgroup_id }} · {{ group.score }}</li></ul>
        <ul v-if="attempt.artifacts?.length"><li v-for="artifact in attempt.artifacts" :key="artifact.id"><a :href="`/api/v1/submissions/${selected?.id}/artifacts/${artifact.id}`">Download {{ artifact.kind }}</a></li></ul>
        <TermButton v-if="attempt.can_cancel" :disabled="busy" @click="action(attempt)">Cancel attempt</TermButton>
      </section>
    </template>
    <TermButton v-if="manager && selected" :disabled="busy" @click="action()">Rejudge on pinned revision</TermButton>
  </dialog>
</template>

<style scoped>
.submission-description { flex-wrap: wrap; }
.submission-actions, .dialog-heading { display: flex; align-items: center; gap: .5rem; }
.dialog-heading { justify-content: space-between; }
dialog { width: min(50rem, 92vw); max-height: 85vh; color: inherit; background: var(--panel); border: 1px solid var(--line); padding: 1.2rem; }
dialog::backdrop { background: #0009; }
.tab-row { overflow: auto; }
.tab-row button { white-space: nowrap; }
pre { overflow: auto; max-height: 28rem; }
.passed { color: var(--green); } .failed { color: #ff8787; }
.submission-row.zero { border-left: 3px solid #ff8787; }
.submission-row.full { border-left: 3px solid var(--green); }
.submission-row.pending { border-left: 3px solid #89baff; }
</style>
