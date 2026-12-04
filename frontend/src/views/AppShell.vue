<script setup lang="ts">
import { RouterLink, RouterView, useRouter } from 'vue-router'
import { computed } from 'vue'
import { useSession } from '../state/session'
import TermButton from '../components/termui/TermButton.vue'
const session = useSession()
const router = useRouter()
const initials = computed(() => (session.user?.display_name ?? 'U').split(/\s+/).map(x => x[0]).slice(0, 2).join('').toUpperCase())
async function logout() { await session.logout(); await router.push('/') }
</script>
<template>
  <div class="app-frame">
    <header class="topbar">
      <RouterLink to="/" class="wordmark"><span class="mark">P</span><span>PODTEST</span></RouterLink>
      <nav><RouterLink to="/">Home</RouterLink><RouterLink to="/find-course">Find course</RouterLink><RouterLink to="/authoring" :class="{ 'router-link-active': $route.path.startsWith('/authoring/') }">Workspace</RouterLink><RouterLink v-if="session.user?.is_admin" to="/admin" :class="{ 'router-link-active': $route.path.startsWith('/admin/') }">Admin</RouterLink></nav>
      <div v-if="session.user" class="account"><span class="avatar">{{ initials }}</span><span class="account-name">{{ session.user.display_name }}</span><TermButton @click="logout">Sign out</TermButton></div>
      <a v-else class="login-link" href="/auth/login">Sign in <span>↗</span></a>
    </header>
    <main><RouterView :key="$route.fullPath" /></main>
    <footer><span>Podtest · programming laboratory</span><span>BUILD / VERIFY / REVIEW</span></footer>
  </div>
</template>

<style>
.contest-layout { display: grid; grid-template-columns: minmax(0, 1fr) minmax(9rem, 14rem); gap: clamp(.75rem, 3vw, 2rem); align-items: start; }
.contest-layout > div { min-width: 0; }
@media (max-width: 640px) { .contest-layout { grid-template-columns: minmax(0, 1fr); } }
</style>
