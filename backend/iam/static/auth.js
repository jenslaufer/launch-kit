// Password visibility toggle for the hosted auth pages. The buttons ship
// hidden, so a page without this script (the sandboxed admin preview) shows
// no dead control. Toggle-button pattern: the name stays "Passwort
// anzeigen", aria-pressed carries the state.
for (const button of document.querySelectorAll('button.pw-toggle')) {
  const input = document.getElementById(button.getAttribute('aria-controls'))
  if (!input) continue
  button.hidden = false
  const set = (show) => {
    input.type = show ? 'text' : 'password'
    button.setAttribute('aria-pressed', String(show))
  }
  button.addEventListener('click', () => set(input.type === 'password'))
  // Submit as a password field, so browsers never store it as plain text.
  input.form?.addEventListener('submit', () => set(false))
}

// A second submit of a data-once form (a double click) would replace the
// answer to the first, the only page that shows a new API key.
for (const form of document.querySelectorAll('form[data-once]')) {
  let sent = false
  form.addEventListener('submit', (event) => {
    if (sent) event.preventDefault()
    sent = true
    setTimeout(() => { sent = false }, 5000) // the user may have stopped the first one
  })
  // Back from the next page: the browser may restore this one as it was.
  window.addEventListener('pageshow', (event) => { if (event.persisted) sent = false })
}
