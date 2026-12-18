// Theme choice: 'system' follows prefers-color-scheme, 'light' and 'dark'
// pin it through data-theme on <html> (see style.css). main.js applies it
// before mount; no inline script, the production CSP is script-src 'self'.
export const THEME_KEY = 'lk-theme'
const CHOICES = ['system', 'light', 'dark']

const valid = (choice) => (CHOICES.includes(choice) ? choice : 'system')

export function getThemeChoice() {
  try {
    return valid(localStorage.getItem(THEME_KEY))
  } catch {
    return 'system' // storage blocked (private mode)
  }
}

export function setThemeChoice(choice) {
  const theme = valid(choice)
  try {
    localStorage.setItem(THEME_KEY, theme)
  } catch {
    // Storage blocked: the choice still holds for this page.
  }
  applyTheme(theme)
}

export function applyTheme(choice = getThemeChoice()) {
  const html = document.documentElement
  if (choice === 'system') html.removeAttribute('data-theme')
  else html.setAttribute('data-theme', choice)
}
