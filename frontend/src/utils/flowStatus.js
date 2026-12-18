// A flow's status as badge tone and locale key. An unknown status reads as a
// draft, as the list always did.
const TONES = { draft: 'neutral', active: 'success', paused: 'warning' }

export function flowStatus(status) {
  const known = Object.hasOwn(TONES, status) ? status : 'draft'
  return { tone: TONES[known], key: `flows.status.${known}` }
}
