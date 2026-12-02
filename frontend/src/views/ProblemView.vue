<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { api, upload } from '../api/client'
import type { Page, Submission } from '../api/types'
import ContestNav from '../components/ContestNav.vue'
import SubmissionList from '../components/SubmissionList.vue'
import TermButton from '../components/termui/TermButton.vue'

type Task = {
  title: string
  execution_available: boolean
  can_manage_submissions: boolean
  can_submit: boolean
  statements: { locale: string; html: string }[]
  languages: { code: string; title: string }[]
}
const route = useRoute()
const path = `/contests/${route.params.id}/problems/${route.params.problemId}`
const task = ref<Task>()
const submissions = ref<Submission[]>([])
const file = ref<File>()
const mode = ref('editor')
const code = ref('')
const language = ref('')
const error = ref('')
const busy = ref(false)
const sourceBytes = computed(() => mode.value === 'file' ? file.value?.size ?? 0 : new TextEncoder().encode(code.value).length)
const limit = 256 * 1024

onMounted(async () => {
  try {
    const [item, page] = await Promise.all([api<Task>(path), api<Page<Submission>>(`${path}/submissions/me`)])
    task.value = item
    language.value = item.languages[0]?.code ?? ''
    submissions.value = page.items
  } catch (cause) { error.value = (cause as Error).message }
})

async function submit() {
  if (busy.value || !sourceBytes.value || sourceBytes.value > limit || !language.value) return
  busy.value = true
  error.value = ''
  try {
    const body = new FormData()
    if (mode.value === 'file' && file.value) body.set('source', file.value)
    else body.set('source', new Blob([code.value], { type: 'text/plain;charset=utf-8' }), 'source.txt')
    body.set('language', language.value)
    submissions.value.unshift(await upload<Submission>(`${path}/submissions`, body))
    file.value = undefined
    code.value = ''
  } catch (cause) { error.value = (cause as Error).message }
  finally { busy.value = false }
}
</script>

<template>
  <div class="contest-layout">
    <div>
      <p v-if="error" class="notice" role="alert">{{ error }}</p>
      <template v-if="task">
        <header class="page-head"><h1>{{ task.title }}</h1></header>
        <article class="statement rendered-document" v-html="task.statements[0]?.html ?? ''" />
        <form v-if="task.execution_available && task.can_submit" class="submit-panel" @submit.prevent="submit">
          <h2>Submit solution</h2>
          <label class="term-field"><span>Language</span><select v-model="language" :disabled="busy"><option v-for="item in task.languages" :key="item.code" :value="item.code">{{ item.title }}</option></select></label>
          <label class="term-field"><span>Source method</span><select v-model="mode" :disabled="busy"><option value="editor">Code editor</option><option value="file">Upload file</option></select></label>
          <label v-if="mode === 'editor'" class="term-field"><span>Source code</span><textarea v-model="code" rows="15" spellcheck="false" autocapitalize="off" :disabled="busy" /></label>
          <label v-else class="term-field"><span>Source file</span><input type="file" :disabled="busy" @change="file = ($event.target as HTMLInputElement).files?.[0]"></label>
          <p v-if="sourceBytes > limit" class="notice">Source exceeds 256 KiB.</p>
          <TermButton type="submit" variant="primary" :disabled="busy || !language || !sourceBytes || sourceBytes > limit">{{ busy ? 'Sending…' : 'Submit' }}</TermButton>
        </form>
        <p v-else class="muted">Submissions are unavailable for this task.</p>
        <section class="section-band"><h2>Submissions</h2><SubmissionList :items="submissions" :manager="task.can_manage_submissions" /></section>
      </template>
    </div>
    <ContestNav />
  </div>
</template>

<style scoped>
.statement { padding: 1rem 0; overflow: auto; }
.submit-panel { position: static; }
.submit-panel h2 { margin: 0; }
textarea { font-family: var(--font-mono); tab-size: 4; }
</style>
