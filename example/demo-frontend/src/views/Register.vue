<template>
  <div class="max-w-sm mx-auto">
    <h2 class="text-2xl font-bold mb-6">Register</h2>
    <div v-if="sent" role="status" class="space-y-2">
      <p class="font-medium">Check your email</p>
      <p class="text-sm text-gray-600">
        We sent a link to {{ email }}. Open it to confirm your address and set your password.
      </p>
    </div>
    <form v-else @submit.prevent="submit" novalidate class="space-y-4">
      <input v-model="name" placeholder="Name" required class="w-full border rounded px-3 py-2 text-sm" />
      <input v-model="email" type="email" placeholder="Email" required class="w-full border rounded px-3 py-2 text-sm" />
      <p v-if="error" class="text-red-600 text-sm">{{ error }}</p>
      <button class="w-full bg-blue-600 text-white rounded py-2 text-sm font-medium hover:bg-blue-700">Register</button>
    </form>
    <p class="mt-4 text-sm text-gray-500">Have an account? <router-link to="/login" class="text-blue-600 hover:underline">Login</router-link></p>
  </div>
</template>

<script setup>
import { ref } from 'vue'
import { iam, endpoints } from '../stores/auth.js'

const name = ref('')
const email = ref('')
const error = ref('')
const sent = ref(false)

const clientId = import.meta.env.VITE_OIDC_CLIENT_ID || ''

// /register only mails a verify link; the password is set behind it.
async function submit() {
  error.value = ''
  try {
    const body = { email: email.value, name: name.value }
    if (clientId) body.client_id = clientId
    await iam(endpoints.register, { method: 'POST', body })
    sent.value = true
  } catch (e) { error.value = e.message }
}
</script>
