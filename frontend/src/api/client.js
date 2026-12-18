import axios from 'axios'
import router from '../router/index.js'

let logoutInProgress = false

function add401Interceptor(client) {
  client.interceptors.response.use(
    (res) => res,
    async (err) => {
      const requestPath = typeof err.config?.url === 'string' ? err.config.url : ''
      const errorCode = err.response?.data?.error
      const preserveSessionForPasswordCheck =
        err.response?.status === 401 &&
        requestPath.endsWith('/password') &&
        errorCode === 'invalid_grant'

      if (err.response?.status === 401 && !logoutInProgress && !preserveSessionForPasswordCheck) {
        logoutInProgress = true
        const { useAuthStore } = await import('../stores/auth.js')
        const auth = useAuthStore()
        auth.logout()
        router.push('/login').finally(() => {
          logoutInProgress = false
        })
      }
      return Promise.reject(err)
    },
  )
}

function createTenantClient(domain) {
  const client = axios.create()

  client.interceptors.request.use(async (config) => {
    const { useTenantStore } = await import('../stores/tenant.js')
    const { useAuthStore } = await import('../stores/auth.js')
    const slug = useTenantStore().currentSlug || 'default'
    config.baseURL = `/t/${slug}/${domain}`
    const auth = useAuthStore()
    if (auth.token) {
      config.headers.Authorization = `Bearer ${auth.token}`
    }
    return config
  })

  add401Interceptor(client)
  return client
}

export const authClient = createTenantClient('auth')
export const marketingClient = createTenantClient('marketing')

export const platformClient = axios.create({ baseURL: '/platform' })
platformClient.interceptors.request.use(async (config) => {
  const { useAuthStore } = await import('../stores/auth.js')
  const auth = useAuthStore()
  if (auth.token) {
    config.headers.Authorization = `Bearer ${auth.token}`
  }
  return config
})
add401Interceptor(platformClient)

export default authClient
