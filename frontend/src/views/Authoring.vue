<script setup lang="ts">
import { nextTick, onMounted, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, upload } from '../api/client'
import type { Contest, Course, Page, Problem } from '../api/types'
import TermButton from '../components/termui/TermButton.vue'

type Report = { title: string; warnings: string[] }
const file = ref<File>()
const report = ref<Report>()
const error = ref('')
const busy = ref(false)
const router = useRouter()
const sections = {
  problems: { title: 'Problems', singular: 'problem', icon: 'P' },
  contests: { title: 'Contests', singular: 'contest', icon: 'T' },
  courses: { title: 'Courses', singular: 'course', icon: 'C' },
} as const
type Section = keyof typeof sections
const kind = useRoute().params.section as Section
const section = sections[kind]
const items = ref<(Problem | Contest | Course)[]>([])
const listing = ref(true)
const listError = ref('')
const listRequest = new AbortController()
let cursor = ''
const showCreate = ref(false)
const titleInput = ref<HTMLInputElement>()
const title = ref('')
const description = ref('')
const openRegistration = ref(false)
const createError = ref('')
const creating = ref(false)

function detailPath(id: string) {
  return kind === 'contests' ? `/contests/${id}/section/problems` : `/${kind}/${id}`
}

async function load() {
  listing.value = true
  listError.value = ''
  try {
    do {
      const query = new URLSearchParams({ scope: 'workspace' })
      if (cursor) query.set('after', cursor)
      const page: Page<Problem | Contest | Course> = await api(`/${kind}?${query}`, { signal: listRequest.signal })
      items.value.push(...page.items)
      cursor = page.next ?? ''
    } while (cursor && !listRequest.signal.aborted)
  } catch (cause) {
    if (!listRequest.signal.aborted) listError.value = cause instanceof Error ? cause.message : 'Could not load workspace'
  } finally { listing.value = false }
}

async function openCreate() {
  showCreate.value = true
  await nextTick()
  titleInput.value?.focus()
}

onMounted(load)
onUnmounted(() => listRequest.abort())

async function create() {
  if (creating.value || !title.value.trim()) return
  creating.value = true
  createError.value = ''
  try {
    const body = { title: title.value, description: description.value, ...(kind === 'courses' ? { open_registration: openRegistration.value } : {}) }
    const { id } = await api<{ id: string }>(`/${kind}`, { method: 'POST', body: JSON.stringify(body) })
    if (!listRequest.signal.aborted) await router.push(detailPath(id))
  } catch (cause) {
    createError.value = cause instanceof Error ? cause.message : 'Could not create resource'
  } finally { creating.value = false }
}

async function inspect() {
  if (!file.value || busy.value) return
  busy.value = true
  error.value = ''
  report.value = undefined
  try {
    const body = new FormData()
    body.set('file', file.value)
    report.value = await upload<Report>('/problems/import/polygon', body)
  } catch (cause) {
    error.value = cause instanceof Error ? cause.message : 'Could not inspect package'
  } finally { busy.value = false }
}
</script>

<template>
  <div class="contest-layout">
    <nav class="workspace-nav" aria-label="Workspace sections">
      <RouterLink v-for="(entry, key) in sections" :key="key" :to="`/authoring/${key}`" :aria-current="key === kind ? 'page' : undefined">
        <span aria-hidden="true">{{ entry.icon }}</span> {{ entry.title }}
      </RouterLink>
    </nav>
    <div class="workspace-content">
      <section class="page-head">
        <p class="eyebrow">AUTHOR WORKSPACE</p>
        <h1>{{ section.title }}</h1>
        <TermButton variant="primary" :aria-expanded="showCreate" @click="openCreate">Create {{ section.singular }}</TermButton>
      </section>
      <form v-if="showCreate" class="editor-form compact-form" @submit.prevent="create">
        <label class="term-field"><span>Title</span><input ref="titleInput" v-model="title" maxlength="200" required :disabled="creating"></label>
        <label class="term-field"><span>Description</span><textarea v-model="description" rows="3" :disabled="creating" /></label>
        <label v-if="kind === 'courses'"><input v-model="openRegistration" type="checkbox" :disabled="creating"> Allow registration</label>
        <div class="button-line">
          <TermButton variant="primary" type="submit" :disabled="creating || !title.trim()">Create</TermButton>
          <TermButton :disabled="creating" @click="showCreate = false">Cancel</TermButton>
        </div>
        <p v-if="createError" class="notice" role="alert">{{ createError }}</p>
      </form>
      <section class="section-band" :aria-label="section.title">
        <div v-if="items.length" class="catalog-list">
          <RouterLink v-for="item in items" :key="item.id" :to="detailPath(item.id)" class="catalog-row">
            <span class="catalog-icon" aria-hidden="true">{{ section.icon }}</span>
            <div><strong>{{ item.title }}</strong><p v-if="item.description">{{ item.description }}</p></div>
            <span class="status">{{ 'status' in item ? item.status : item.can_manage ? 'Managed' : 'Editor' }}</span>
            <span aria-hidden="true">↗</span>
          </RouterLink>
        </div>
        <p v-if="listing" class="muted" role="status">Loading…</p>
        <div v-else-if="listError">
          <p class="notice" role="alert">{{ listError }}</p>
          <TermButton @click="load">Retry</TermButton>
        </div>
        <p v-else-if="!items.length" class="muted">No {{ section.title.toLowerCase() }} in your workspace yet.</p>
      </section>
      <form v-if="kind === 'problems'" class="editor-form compact-form" @submit.prevent="inspect">
        <h2>Inspect Polygon ZIP</h2>
        <p>This checks package metadata only. It does not create a problem or an executable revision.</p>
        <input type="file" aria-label="Polygon ZIP" accept=".zip,application/zip" :disabled="busy" @change="file = ($event.target as HTMLInputElement).files?.[0]">
        <TermButton type="submit" :disabled="!file || busy">{{ busy ? 'Inspecting…' : 'Inspect ZIP' }}</TermButton>
        <p v-if="error" class="notice" role="alert">{{ error }}</p>
        <div v-if="report" class="notice" role="status"><strong>{{ report.title }}</strong><ul><li v-for="warning in report.warnings" :key="warning">{{ warning }}</li></ul></div>
      </form>
    </div>
  </div>
</template>

<style scoped>
.workspace-nav { grid-column: 2; grid-row: 1; display: grid; gap: .35rem; margin: 0; padding: 1rem 0; width: auto; order: initial; overflow: visible; }
.workspace-nav a { display: block; padding: .55rem .7rem; border: 1px solid var(--line); }
.workspace-nav a span { color: var(--muted); font-family: var(--font-mono); margin-right: .35rem; }
.workspace-nav a:hover, .workspace-nav a[aria-current='page'] { border-color: currentColor; font-weight: bold; }
.workspace-content { grid-column: 1; grid-row: 1; }
.catalog-row { overflow-wrap: anywhere; }
@media (max-width: 640px) {
  .workspace-nav { grid-column: 1; }
  .workspace-content { grid-row: 2; }
  .workspace-content .page-head { padding-top: 0; }
}
</style>
