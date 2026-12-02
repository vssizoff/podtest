<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { api } from '../api/client'
import type { Course, Page } from '../api/types'
import TermButton from '../components/termui/TermButton.vue'

const props = defineProps<{ discover?: boolean }>()
const router = useRouter()
const courses = ref<Course[]>([])
const next = ref('')
const busy = ref(false)
const error = ref('')

async function load() {
  busy.value = true
  error.value = ''
  try {
    const query = new URLSearchParams({ scope: props.discover ? 'open' : 'mine', after: next.value })
    const page = await api<Page<Course>>(`/courses?${query}`)
    courses.value.push(...page.items)
    next.value = page.next ?? ''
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

onMounted(load)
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
  <TermButton v-if="next" :disabled="busy" @click="load">Load more</TermButton>
</template>
