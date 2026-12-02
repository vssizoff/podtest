<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '../api/client'
import type { Contest, ContestProblem, Material, Page } from '../api/types'

const route = useRoute()
const id = String(route.params.id)
const path = `/contests/${id}`
const course = ref('')
const contests = ref<Contest[]>([])
const tasks = ref<ContestProblem[]>([])
const progress = ref<Record<string, string>>({})
const manager = ref(false)
const scoreboard = ref(false)
const theory = ref(false)
const error = ref('')
const expanded = ref(false)
let timer: ReturnType<typeof setInterval> | undefined

async function refresh() {
  progress.value = await api(`${path}/progress`)
}

onMounted(async () => {
  timer = setInterval(() => { void refresh().catch(() => {}) }, 4000)
  try {
    const [contest, settings, materials, problems, siblings] = await Promise.all([
      api<Contest>(path), api<{ scoreboard_visibility: string }>(`${path}/settings`),
      api<Page<Material>>(`${path}/materials`), api<Page<ContestProblem>>(`${path}/problems`),
      api<Page<Contest> & { course_id?: string }>(`${path}/course?${new URLSearchParams({ course: String(route.query.course ?? '') })}`),
    ])
    manager.value = contest.can_manage
    scoreboard.value = contest.can_manage || settings.scoreboard_visibility === 'contest'
    theory.value = materials.items.length > 0
    tasks.value = problems.items
    course.value = siblings.course_id ?? ''
    contests.value = siblings.items
    await refresh()
  } catch (cause) { error.value = (cause as Error).message }
})
onUnmounted(() => clearInterval(timer))

const link = (path: string) => ({ path, query: course.value ? { course: course.value } : {} })
const states: Record<string, string> = { zero: 'Zero points', full: 'Full score', pending: 'Judging' }
</script>

<template>
  <aside class="contest-nav" aria-label="Contest navigation">
    <RouterLink :to="link(`${path}/section/mine`)">My submissions</RouterLink>
    <RouterLink v-if="scoreboard" :to="link(`${path}/section/scoreboard`)">Scoreboard</RouterLink>
    <RouterLink v-if="theory" :to="link(`${path}/section/materials`)">Theory</RouterLink>
    <template v-if="manager">
      <RouterLink :to="link(`${path}/section/all`)">All submissions</RouterLink>
      <RouterLink :to="link(`${path}/section/problems`)">Manage problems</RouterLink>
      <RouterLink v-if="!theory" :to="link(`${path}/section/materials`)">Manage theory</RouterLink>
      <RouterLink :to="link(`${path}/section/settings`)">Settings</RouterLink>
      <RouterLink :to="link(`${path}/section/participants`)">Participants</RouterLink>
      <RouterLink :to="link(`${path}/section/grader`)">Grader</RouterLink>
    </template>
    <div v-if="contests.length" class="course-menu" @keydown.esc="expanded = false">
      <button type="button" :aria-expanded="expanded" @click="expanded = !expanded">Course contests ▾</button>
      <div class="course-links" :class="{ expanded }">
        <RouterLink v-for="contest in contests" :key="contest.id" :to="link(`/contests/${contest.id}`)" :aria-current="contest.id === id ? 'true' : undefined">{{ contest.title }}</RouterLink>
      </div>
    </div>
    <div v-for="(task, index) in tasks" :key="task.id" class="task-link">
      <RouterLink :to="link(`${path}/problems/${task.id}`)" :class="progress[task.id]" :aria-label="`${index + 1}. ${task.title}${progress[task.id] ? ` — ${states[progress[task.id]!]}` : ''}`">
        <span>{{ index + 1 }}. {{ task.title }}</span>
      </RouterLink>
      <span class="task-tooltip" aria-hidden="true">{{ task.title }}</span>
    </div>
    <p v-if="error" class="notice">{{ error }}</p>
  </aside>
</template>

<style scoped>
.contest-nav { display: grid; gap: .35rem; align-content: start; padding: 1rem 0; }
.contest-nav a, .course-menu button { display: block; padding: .55rem .7rem; border: 1px solid var(--line); overflow-wrap: anywhere; }
.contest-nav a:hover, .contest-nav a.router-link-exact-active, .contest-nav a[aria-current=true] { border-color: currentColor; font-weight: bold; }
.course-menu button { width: 100%; text-align: left; color: inherit; background: var(--panel); cursor: pointer; }
.course-links { display: none; padding-left: .7rem; }
.course-menu:hover .course-links, .course-menu:focus-within .course-links, .course-links.expanded { display: grid; }
.task-link { position: relative; min-width: 0; }
.task-link a span { display: block; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.task-tooltip { display: none; position: absolute; z-index: 2; top: 0; right: 100%; width: max-content; max-width: 70vw; overflow-wrap: anywhere; background: var(--panel); border: 1px solid var(--line); padding: .55rem; }
.task-link:hover .task-tooltip, .task-link:focus-within .task-tooltip { display: block; }
.zero { color: #ff8787; } .full { color: var(--green); } .pending { color: #89baff; }
</style>
