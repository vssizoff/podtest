<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '../api/client'
import type { Page } from '../api/types'
import TermButton from '../components/termui/TermButton.vue'

type Invoker = { id: string; status: 'online' | 'offline' | 'unavailable'; last_heartbeat: string; protocol_version: number; capabilities: string[]; capacity: number; load: number }
type Resource = { id: string; title: string; created_at: string; archived_at?: string; status?: string; hidden?: boolean; open_registration?: boolean }
type Submission = { id: string; submitted_at: string; contest_title: string; problem_title: string; submitter_name: string; language: string; attempt_number?: number; status?: string; verdict?: string }
type Account = { id: string; display_name: string; email: string; status: string; is_admin: boolean }
type Queue = { waiting: number; queued: number; assigned: number; running: number; oldest_at: string | null; observed_at: string }

const sections = {
  submissions: 'Submissions', invokers: 'Invokers', courses: 'Courses', contests: 'Contests', problems: 'Problems', users: 'Users',
}
const section = String(useRoute().params.section) as keyof typeof sections
const invokers = ref<Invoker[]>([])
const resources = ref<Resource[]>([])
const submissions = ref<Submission[]>([])
const users = ref<Account[]>([])
const queue = ref<Queue>()
const next = ref('')
const busy = ref(false)
const error = ref('')

function date(value: string) { return new Date(value).toLocaleString() }

async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try { await action() }
  catch (cause) { error.value = cause instanceof Error ? cause.message : 'Request failed' }
  finally { busy.value = false }
}

const load = (more = false) => run(async () => {
  const path = `/admin/${section}${more ? `?after=${encodeURIComponent(next.value)}` : ''}`
  if (section === 'submissions') {
    const [page, snapshot] = await Promise.all([api<Page<Submission>>(path), api<Queue>('/admin/queue')])
    submissions.value = more ? submissions.value.concat(page.items) : page.items
    queue.value = snapshot
    next.value = page.next ?? ''
  } else if (section === 'invokers') {
    const page = await api<Page<Invoker>>(path)
    invokers.value = more ? invokers.value.concat(page.items) : page.items
    next.value = page.next ?? ''
  } else if (section === 'users') {
    const page = await api<Page<Account>>(path)
    users.value = more ? users.value.concat(page.items) : page.items
    next.value = page.next ?? ''
  } else {
    const page = await api<Page<Resource>>(path)
    resources.value = more ? resources.value.concat(page.items) : page.items
    next.value = page.next ?? ''
  }
})

const grant = (user: Account) => run(async () => {
  if (!window.confirm(`Grant administrator access to ${user.display_name} (${user.email || user.id})?`)) return
  await api(`/admin/admins/${user.id}`, { method: 'PUT' })
  user.is_admin = true
})

onMounted(() => load())
</script>

<template>
  <section class="page-head"><h1>Administration</h1></section>
  <nav aria-label="Administration" class="admin-nav">
    <RouterLink v-for="(title, key) in sections" :key="key" :to="`/admin/${key}`">{{ title }}</RouterLink>
  </nav>
  <section class="section-band">
    <h2>{{ sections[section] }}</h2>
    <TermButton :disabled="busy" @click="load()">Refresh</TermButton>
    <p v-if="error" class="notice" role="alert">{{ error }}</p>
    <template v-if="section === 'submissions'">
      <div v-if="queue" class="notice">
        <strong>Queue: {{ queue.waiting + queue.queued }} waiting to be assigned</strong>
        <div>Waiting for admission: {{ queue.waiting }} · Queued: {{ queue.queued }} · Assigned: {{ queue.assigned }} · Running: {{ queue.running }}</div>
        <div v-if="queue.oldest_at">Oldest waiting since {{ date(queue.oldest_at) }}</div>
        <small>Updated {{ date(queue.observed_at) }}</small>
      </div>
      <div v-if="submissions.length" class="table-scroll"><table>
        <thead><tr><th>Submitted</th><th>Contest</th><th>Problem</th><th>User</th><th>Language</th><th>Latest attempt</th><th>Verdict</th></tr></thead>
        <tbody><tr v-for="item in submissions" :key="item.id">
          <td :title="item.id">{{ date(item.submitted_at) }}</td><td>{{ item.contest_title }}</td><td>{{ item.problem_title }}</td>
          <td>{{ item.submitter_name }}</td><td>{{ item.language }}</td><td>{{ item.attempt_number ? `#${item.attempt_number} · ${item.status}` : '—' }}</td><td>{{ item.verdict ?? '—' }}</td>
        </tr></tbody>
      </table></div>
      <p v-else-if="!busy && !error" class="muted">No submissions.</p>
    </template>
    <template v-else-if="section === 'invokers'">
      <div v-if="invokers.length" class="table-scroll"><table>
        <thead><tr><th>Invoker ID</th><th>Status</th><th>Last heartbeat</th><th>Load / capacity</th><th>Capabilities</th><th>Protocol</th></tr></thead>
        <tbody><tr v-for="item in invokers" :key="item.id">
          <td><code>{{ item.id }}</code></td><td>{{ item.status }}</td><td>{{ date(item.last_heartbeat) }}</td>
          <td>{{ item.load }} / {{ item.capacity }}</td><td>{{ item.capabilities.join(', ') || '—' }}</td><td>{{ item.protocol_version }}</td>
        </tr></tbody>
      </table></div>
      <p v-else-if="!busy && !error" class="muted">No registered invokers.</p>
    </template>
    <template v-else-if="section === 'users'">
      <p>Users appear here after signing in. Administrators can grant access to other active accounts.</p>
      <div v-if="users.length" class="table-scroll"><table>
        <thead><tr><th>User</th><th>Email</th><th>Status</th><th>Administrator access</th></tr></thead>
        <tbody><tr v-for="item in users" :key="item.id">
          <td>{{ item.display_name }}<br><code>{{ item.id }}</code></td><td>{{ item.email || '—' }}</td><td>{{ item.status }}</td>
          <td><span v-if="item.is_admin">Administrator</span><TermButton v-else-if="item.status === 'active'" :disabled="busy" @click="grant(item)">Make admin</TermButton><span v-else>—</span></td>
        </tr></tbody>
      </table></div>
      <p v-else-if="!busy && !error" class="muted">No users.</p>
    </template>
    <template v-else>
      <div v-if="resources.length" class="table-scroll"><table>
        <thead><tr><th>Title</th><th>ID</th><th>Created</th><th>Status</th></tr></thead>
        <tbody><tr v-for="item in resources" :key="item.id">
          <td>{{ item.title }}</td><td><code>{{ item.id }}</code></td><td>{{ date(item.created_at) }}</td>
          <td>{{ item.archived_at ? 'Archived' : item.status || 'Active' }}<span v-if="item.hidden"> · Hidden</span><span v-if="section === 'courses' && !item.archived_at"> · Registration {{ item.open_registration ? 'open' : 'closed' }}</span></td>
        </tr></tbody>
      </table></div>
      <p v-else-if="!busy && !error" class="muted">No {{ section }}.</p>
    </template>
    <p v-if="busy" class="muted">Loading…</p>
    <TermButton v-if="next" :disabled="busy" @click="load(true)">Load more</TermButton>
  </section>
</template>

<style scoped>
.admin-nav { display: flex; flex-wrap: wrap; gap: .75rem; }
.admin-nav .router-link-active { text-decoration: underline; font-weight: bold; }
.table-scroll { margin-block: 1rem; }
</style>
