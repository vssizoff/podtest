<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import type { Contest, Course, Page } from '../api/types'
import TermButton from '../components/termui/TermButton.vue'
import ResourceMembers from '../components/ResourceMembers.vue'

const path = `/courses/${String(useRoute().params.id)}`
const router = useRouter()
const course = ref<Course>()
const contests = ref<Contest[]>([])
const choices = ref<Contest[]>([])
const selected = ref('')
const linkHidden = ref(false)
const error = ref('')
const busy = ref(true)

async function loadContests() {
  contests.value = (await api<Page<Contest>>(`${path}/contests`)).items
}

onMounted(async () => {
  try {
    course.value = await api<Course>(path)
    await loadContests()
    if (course.value.can_manage) {
      let cursor: string | undefined
      do {
        const page: Page<Contest> = await api(`/contests${cursor ? `?after=${encodeURIComponent(cursor)}` : ''}`)
        choices.value.push(...page.items.filter(item => item.can_manage))
        cursor = page.next
      } while (cursor)
    }
  } catch (cause) {
    error.value = cause instanceof Error ? cause.message : 'Could not load course'
  } finally { busy.value = false }
})

async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try { await action() }
  catch (cause) { error.value = (cause as Error).message }
  finally { busy.value = false }
}

const attach = () => run(async () => {
  if (!selected.value) return
  await api(`${path}/contests`, { method: 'POST', body: JSON.stringify({
    contest_id: selected.value, position: contests.value.length, hidden: linkHidden.value || undefined,
  }) })
  selected.value = ''
  linkHidden.value = false
  await loadContests()
})

const saveRegistration = () => run(async () => {
  const item = course.value
  if (!item) return
  const next = !item.open_registration
  await api(path, { method: 'PATCH', body: JSON.stringify({ title: item.title, description: item.description, open_registration: next }) })
  item.open_registration = next
})

const archiveCourse = () => run(async () => {
  if (!window.confirm(`Archive “${course.value?.title}”? Course registration and access through this course will end.`)) return
  await api(path, { method: 'DELETE' })
  await router.push('/find-course')
})

const unlinkContest = (contest: Contest) => run(async () => {
  if (!window.confirm(`Unlink “${contest.title}” from this course?`)) return
  await api(`${path}/contests/${contest.id}`, { method: 'DELETE' })
  contests.value = contests.value.filter(item => item.id !== contest.id)
})

const toggleHidden = (contest: Contest) => run(async () => {
  const hidden = !contest.hidden
  await api(`${path}/contests/${contest.id}`, { method: 'PATCH', body: JSON.stringify({ hidden }) })
  contest.hidden = hidden
})
</script>

<template>
  <RouterLink to="/courses">← Courses</RouterLink>
  <section v-if="course" class="page-head">
    <p class="eyebrow">COURSE</p><h1>{{ course.title }}</h1><p>{{ course.description }}</p>
    <TermButton v-if="course.can_manage" :disabled="busy" @click="saveRegistration">{{ course.open_registration ? 'Close registration' : 'Open registration' }}</TermButton>
    <TermButton v-if="course.can_manage" :disabled="busy" @click="archiveCourse">Archive course</TermButton>
  </section>
  <p v-if="error" class="notice" role="alert">{{ error }}</p>
  <p v-if="busy" class="muted">Loading…</p>
  <section v-if="course" class="section-band">
    <h2>Contests</h2>
    <div v-if="contests.length" class="catalog-list">
      <div v-for="contest in contests" :key="contest.id" class="catalog-row">
        <span class="catalog-icon">T</span>
        <div>
          <RouterLink :to="{ path: `/contests/${contest.id}`, query: { course: course.id } }"><strong>{{ contest.title }}</strong> ↗</RouterLink>
          <p>{{ contest.description }}</p>
        </div>
        <span class="status">{{ contest.hidden ? 'Hidden · in development' : contest.status }}</span>
        <div v-if="course.can_manage && contest.can_manage">
          <TermButton :disabled="busy" @click="toggleHidden(contest)">{{ contest.hidden ? 'Show contest' : 'Hide contest' }}</TermButton>
          <TermButton :disabled="busy" @click="unlinkContest(contest)">Unlink contest</TermButton>
        </div>
      </div>
    </div>
    <p v-else-if="!busy" class="muted">No visible contests linked to this course.</p>
    <form v-if="course.can_manage" class="editor-form compact-form" @submit.prevent="attach">
      <label class="term-field"><span>Link an existing contest</span>
        <select v-model="selected" :disabled="busy"><option value="">Choose a contest</option><option v-for="contest in choices.filter(c => !contests.some(link => link.id === c.id))" :key="contest.id" :value="contest.id">{{ contest.title }}</option></select>
      </label>
      <label><input v-model="linkHidden" type="checkbox" :disabled="busy"> Link as hidden (managers only, in all courses)</label>
      <TermButton type="submit" :disabled="busy || !selected">Link contest</TermButton>
    </form>
  </section>
  <ResourceMembers v-if="course?.can_manage" :path="`${path}/members`" :roles="['manager', 'teacher', 'student', 'viewer']" />
</template>
