<script setup lang="ts">
import { computed, ref } from 'vue'
import { api } from '../api/client'
import type { Material, Page } from '../api/types'
import TermButton from './termui/TermButton.vue'

type Revision = { id: string; revision_number: number; source?: string; format: string; rendered_html: string }
const emit = defineEmits<{ saved: [] }>()
const props = defineProps<{ contest: string; attachments: Material[] }>()
const id = ref('')
const title = ref('')
const source = ref('')
const file = ref<File>()
const fileInput = ref<HTMLInputElement>()
const format = ref('markdown')
const preview = ref('')
const visibility = ref('contest')
const history = ref<Revision[]>([])
const selected = ref('')
const busy = ref(false)
const error = ref('')
const attached = computed(() => props.attachments.find(item => item.material_id === id.value.trim()))
const position = ref(0)
const editingSettings = ref(false)

function resetEditor() {
  history.value = []
  selected.value = ''
  source.value = ''
  preview.value = ''
  format.value = 'markdown'
  visibility.value = 'contest'
  editingSettings.value = false
  clearFile()
}

function clearFile() {
  file.value = undefined
  if (fileInput.value) fileInput.value.value = ''
}

async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try { await action() } catch (cause) {
    error.value = cause instanceof Error ? cause.message : 'Could not update material'
  } finally { busy.value = false }
}

const body = () => JSON.stringify({ format: format.value, source: source.value })
const revisions = () => `/materials/${encodeURIComponent(id.value.trim())}/revisions`
const load = () => run(async () => {
  history.value = (await api<Page<Revision>>(revisions())).items ?? []
  selected.value = history.value.find(item => item.id === attached.value?.material_revision_id)?.id ?? history.value[0]?.id ?? ''
  restore()
})
const render = () => run(async () => {
  preview.value = (await api<{ html: string }>('/materials/render', { method: 'POST', body: body() })).html
})
const save = () => run(async () => {
  if (!id.value.trim()) {
    const material = await api<{ id: string }>('/materials', { method: 'POST', body: JSON.stringify({ title: title.value }) })
    id.value = material.id
  }
  let payload: string | FormData = body()
  if (file.value) {
    const form = new FormData()
    form.set('format', format.value)
    form.set('source', source.value)
    form.set('file', file.value)
    payload = form
  }
  const revision = await api<Revision>(revisions(), { method: 'POST', body: payload })
  clearFile()
  history.value = [revision, ...history.value]
  selected.value = revision.id
  preview.value = revision.rendered_html
})
const attach = () => run(async () => {
  await api(`/contests/${props.contest}/materials`, { method: 'POST', body: JSON.stringify({
    material_id: id.value.trim(), material_revision_id: selected.value,
    position: Math.max(-1, ...props.attachments.map(item => item.position)) + 1, visibility: visibility.value, create_only: true,
  }) })
  emit('saved')
})
const changeRevision = () => run(async () => {
  await api(`/contests/${props.contest}/materials/${encodeURIComponent(id.value.trim())}/attachment/revision`, {
    method: 'PUT', body: JSON.stringify({ material_revision_id: selected.value }),
  })
  editingSettings.value = false
  emit('saved')
})
function editSettings() {
  if (!attached.value) return
  position.value = attached.value.position
  visibility.value = attached.value.visibility
  editingSettings.value = true
}
const saveSettings = () => run(async () => {
  if (!attached.value) return
  await api(`/contests/${props.contest}/materials/${attached.value.material_id}/attachment`, { method: 'PATCH', body: JSON.stringify({
    position: position.value, visibility: visibility.value,
  }) })
  editingSettings.value = false
  emit('saved')
})
function restore() {
  const revision = history.value.find(item => item.id === selected.value)
  preview.value = revision?.rendered_html ?? ''
  source.value = revision?.source ?? ''
  format.value = revision?.format ?? 'markdown'
  clearFile()
}
</script>

<template>
  <form class="editor-form compact-form" @submit.prevent="save">
    <h2>Theory editor</h2>
    <p v-if="error" class="notice" role="alert">{{ error }}</p>
    <label class="term-field"><span>Existing material ID</span><input v-model="id" :disabled="busy" @input="resetEditor"></label>
    <TermButton :disabled="busy || !id.trim()" @click="load">Load revision history</TermButton>
    <label v-if="!id.trim()" class="term-field"><span>New material title</span><input v-model="title" required :disabled="busy"></label>
    <label class="term-field"><span>Format</span><select v-model="format" :disabled="busy"><option value="markdown">Markdown</option><option value="latex">LaTeX</option></select></label>
    <label class="term-field"><span>Source</span><textarea v-model="source" rows="10" :disabled="busy" /></label>
    <label class="term-field"><span>Optional attachment (up to 8 MiB)</span><input ref="fileInput" type="file" :disabled="busy" @change="file = ($event.target as HTMLInputElement).files?.[0]"></label>
    <TermButton :disabled="busy || !source.trim()" @click="render">Preview</TermButton>
    <TermButton type="submit" :disabled="busy || !source.trim() || (!id.trim() && !title.trim()) || (file?.size ?? 0) > 8 * 1024 * 1024">Save revision</TermButton>
    <article v-if="preview" class="rendered-document" v-html="preview" />
    <template v-if="history.length">
      <label class="term-field"><span>Revision history</span><select v-model="selected" :disabled="busy" @change="restore"><option v-for="revision in history" :key="revision.id" :value="revision.id">#{{ revision.revision_number }}</option></select></label>
      <TermButton v-if="attached" :disabled="busy || !selected || selected === attached.material_revision_id" @click="changeRevision">Change pinned revision</TermButton>
      <TermButton v-if="attached && !editingSettings" :disabled="busy" @click="editSettings">Edit attachment settings</TermButton>
      <template v-if="!attached || editingSettings">
        <label v-if="attached" class="term-field"><span>Position</span><input v-model.number="position" type="number" min="0" step="1" :disabled="busy"></label>
        <label class="term-field"><span>Visibility</span><select v-model="visibility" :disabled="busy"><option value="contest">Contest</option><option value="managers">Managers</option></select></label>
        <TermButton v-if="attached" :disabled="busy || !Number.isInteger(position) || position < 0" @click="saveSettings">Save attachment settings</TermButton>
        <TermButton v-else :disabled="busy || !selected" @click="attach">Attach material</TermButton>
      </template>
    </template>
  </form>
</template>
