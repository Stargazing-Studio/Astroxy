import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'

const routes: RouteRecordRaw[] = [
  { path: '/', redirect: '/dashboard' },
  { path: '/dashboard', name: 'dashboard', component: () => import('@/views/DashboardView.vue'), meta: { title: 'Dashboard' } },
  { path: '/proxies', name: 'proxies', component: () => import('@/views/ProxiesView.vue'), meta: { title: 'Proxies' } },
  { path: '/groups', name: 'groups', component: () => import('@/views/GroupsView.vue'), meta: { title: 'Groups' } },
  { path: '/subscriptions', name: 'subscriptions', component: () => import('@/views/SubscriptionsView.vue'), meta: { title: 'Subscriptions' } },
  { path: '/settings', name: 'settings', component: () => import('@/views/SettingsView.vue'), meta: { title: 'Settings' } },
]

const router = createRouter({
  history: createWebHistory(),
  routes,
})

export default router
