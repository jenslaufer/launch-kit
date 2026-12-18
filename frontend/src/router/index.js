import { createRouter, createWebHistory } from 'vue-router'
import { useAuthStore } from '../stores/auth.js'
import { useTenantStore } from '../stores/tenant.js'
import AppLayout from '../components/AppLayout.vue'

// One restore per page load; navigations that start while it runs await the same promise.
let restoring = null

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', redirect: '/dashboard' },
    {
      path: '/login',
      component: () => import('../views/LoginView.vue'),
    },
    {
      path: '/',
      component: AppLayout,
      children: [
        // `meta.titleKey` is the locale key of the page title; each view
        // renders it in its own PageHeader.
        { path: 'dashboard', component: () => import('../views/DashboardView.vue'), meta: { titleKey: 'nav.dashboard' } },
        { path: 'users', component: () => import('../views/UsersView.vue'), meta: { titleKey: 'nav.users' } },
        { path: 'clients', component: () => import('../views/ClientsView.vue'), meta: { titleKey: 'nav.clients' } },
        { path: 'branding', component: () => import('../views/BrandingView.vue'), meta: { titleKey: 'nav.branding' } },
        { path: 'contacts', component: () => import('../views/ContactsView.vue'), meta: { titleKey: 'nav.contacts' } },
        { path: 'segments', component: () => import('../views/SegmentsView.vue'), meta: { titleKey: 'nav.segments' } },
        { path: 'mails', component: () => import('../views/MailsView.vue'), meta: { titleKey: 'nav.mails' } },
        // A mail is edited on its own page with a live preview; /new opens it empty.
        { path: 'mails/new', component: () => import('../views/MailEditorView.vue'), meta: { titleKey: 'mails.new' } },
        { path: 'mails/:id', component: () => import('../views/MailEditorView.vue'), meta: { titleKey: 'mails.edit' } },
        { path: 'campaigns', component: () => import('../views/CampaignsView.vue'), meta: { titleKey: 'nav.campaigns' } },
        // One page for both: /new opens an empty editor; an id opens a draft
        // as the editor and any other campaign read-only.
        { path: 'campaigns/new', component: () => import('../views/CampaignDetailView.vue'), meta: { titleKey: 'campaigns.new' } },
        { path: 'campaigns/:id', component: () => import('../views/CampaignDetailView.vue'), meta: { titleKey: 'campaigns.detail.title' } },
        { path: 'flows', component: () => import('../views/FlowsView.vue'), meta: { titleKey: 'nav.flows' } },
        // One page for both: /new opens an empty editor; an id shows the flow
        // read-only, with the editor below for a draft or paused flow.
        { path: 'flows/new', component: () => import('../views/FlowDetailView.vue'), meta: { titleKey: 'flows.new' } },
        { path: 'flows/:id', component: () => import('../views/FlowDetailView.vue'), meta: { titleKey: 'flows.detail.title' } },
        { path: 'tenants', component: () => import('../views/TenantsView.vue'), meta: { titleKey: 'nav.tenants' } },
        { path: 'tenants/:id', component: () => import('../views/TenantDetailView.vue'), meta: { titleKey: 'tenantDetail.title' } },
        { path: 'settings', component: () => import('../views/SettingsView.vue'), meta: { titleKey: 'nav.settings' } },
        // Platform admins only (guard below); linked from the build commit in the sidebar.
        {
          path: 'styleguide',
          component: () => import('../views/StyleguideView.vue'),
          meta: { titleKey: 'styleguide.title', platformOnly: true },
        },
      ],
    },
  ],
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  if (to.path !== '/login' && !auth.token) {
    return '/login'
  }
  if (to.path === '/login' && auth.token) {
    return '/dashboard'
  }
  if (auth.token) {
    restoring ??= auth.restore()
    await restoring
  }
  // After restore(): on a reload the platform flag is only known once the
  // tenant list has loaded, so checking earlier would bounce platform admins.
  // A failed load (not the 403 a tenant admin gets) leaves the flag unknown;
  // the page then opens rather than bouncing a platform admin.
  const tenantStore = useTenantStore()
  if (to.meta.platformOnly && !tenantStore.isPlatformAdmin && !tenantStore.loadError) {
    return '/dashboard'
  }
})

export default router
