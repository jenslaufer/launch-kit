import axios from 'axios'

export async function loginApi(email, password, tenantSlug = '', otp = '') {
  const slug = tenantSlug || import.meta.env.VITE_DEFAULT_TENANT || 'default'
  const { data } = await axios.post(`/t/${slug}/auth/login`, {
    email,
    password,
    ...(otp && { otp }),
  })
  return data
}
