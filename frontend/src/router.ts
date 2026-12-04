import { createRouter, createWebHistory } from 'vue-router'
import { useSession } from './state/session'
import AppShell from './views/AppShell.vue'
import Overview from './views/Overview.vue'
import Collection from './views/Collection.vue'
import ContestView from './views/ContestView.vue'
import ProblemView from './views/ProblemView.vue'
import Authoring from './views/Authoring.vue'
import CourseDetail from './views/CourseDetail.vue'
import ProblemDetail from './views/ProblemDetail.vue'
import Administration from './views/Administration.vue'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', component: AppShell, children: [
      { path: '', component: Overview },
      { path: 'courses', component: Collection },
      { path: 'find-course', component: Collection, props: { discover: true } },
      { path: 'admin', redirect: '/admin/submissions' },
      { path: 'admin/:section(invokers|courses|contests|problems|submissions|users)', component: Administration, meta: { admin: true } },
      { path: 'courses/:id', component: CourseDetail },
      { path: 'problems/:id', component: ProblemDetail },
      { path: 'contests/:id', component: ContestView },
      { path: 'contests/:id/section/:section', component: ContestView },
      { path: 'contests/:id/problems/:problemId', component: ProblemView },
      { path: 'authoring', children: [
        { path: '', redirect: '/authoring/problems' },
        { path: ':section(problems|contests|courses)', component: Authoring },
      ] },
    ] },
  ],
})

router.beforeEach(async to => {
  const session = useSession()
  if (!session.loaded) await session.load().catch(() => undefined)
  if (!session.user && to.path !== '/') return { path: '/' }
  if (to.meta.admin && !session.user?.is_admin) {
    await session.load().catch(() => undefined)
    if (!session.user?.is_admin) return { path: '/' }
  }
})
