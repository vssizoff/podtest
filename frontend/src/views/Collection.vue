<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { api } from '../api/client'
import type { Course, Page } from '../api/types'
import TermButton from '../components/termui/TermButton.vue'

const props = defineProps<{ discover?: boolean }>()
const router = useRouter()
const courses = ref<Course[]>([])
const archived = ref<Course[]>([])
const next = ref('')
const nextArchived = ref('')
const busy = ref(false)
const error = ref('')

async function load(scope: 'open' | 'mine' | 'archived') {
  busy.value = true
  error.value = ''
  try {
    const isArchive = scope === 'archived'
    const cursor = isArchive ? nextArchived : next
    const list = isArchive ? archived : courses
    const query = new URLSearchParams({ scope, after: cursor.value })
    const page = await api<Page<Course>>(`/courses?${query}`)
    list.value.push(...page.items)
    cursor.value = page.next ?? ''
  } catch (cause) {
    error.value = (cause as Error).message
  } finally { busy.value = false }
}

async function register(id: string) {
  busy.value = true
  error.value = ''
  try {
    await api(`/courses/${id}/register`, { method: 'POST' })
    await router.push(`/courses/${id}`)
  } catch (cause) {
    error.value = (cause as Error).message
  } finally { busy.value = false }
}

const loadCurrent = () => load(props.discover ? 'open' : 'mine')
onMounted(async () => {
  await loadCurrent()
  if (props.discover && !error.value) await load('archived')
})
</script>

<template>
  <section class="page-head"><h1>{{ discover ? 'Find course' : 'My courses' }}</h1></section>
  <p v-if="error" class="notice" role="alert">{{ error }}</p>
  <div class="catalog-list">
    <div v-for="course in courses" :key="course.id" class="catalog-row">
      <span class="catalog-icon" aria-hidden="true">C</span>
      <div>
        <strong v-if="discover">{{ course.title }}</strong>
        <RouterLink v-else :to="`/courses/${course.id}`"><strong>{{ course.title }}</strong></RouterLink>
        <p>{{ course.description }}</p>
      </div>
      <TermButton v-if="discover" :disabled="busy" @click="register(course.id)">Register</TermButton>
    </div>
  </div>
  <p v-if="!busy && !error && !courses.length" class="muted">{{ discover ? 'No open courses.' : 'You have no registered courses.' }}</p>
  <TermButton v-if="next" :disabled="busy" @click="loadCurrent">Load more</TermButton>
  <section v-if="discover" class="section-band">
    <h2>Archived</h2>
    <div class="catalog-list">
      <div v-for="course in archived" :key="course.id" class="catalog-row">
        <span class="catalog-icon" aria-hidden="true">C</span>
        <div><strong>{{ course.title }}</strong><p>{{ course.description }}</p></div>
      </div>
    </div>
    <p v-if="!busy && !error && !archived.length" class="muted">No archived courses.</p>
    <TermButton v-if="nextArchived" :disabled="busy" @click="load('archived')">Load more archived courses</TermButton>
  </section>
</template>
