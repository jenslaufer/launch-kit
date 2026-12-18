import { authClient } from './client.js'

export const changePassword = (currentPassword, newPassword) =>
  authClient
    .post('/password', {
      current_password: currentPassword,
      new_password: newPassword,
    })
    .then((r) => r.data)
