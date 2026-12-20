import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import BrandingView from '../BrandingView.vue'
import { useToastStore } from '../../stores/toast.js'
import { useTenantStore } from '../../stores/tenant.js'
import PageHeader from '../../components/PageHeader.vue'
import BaseModal from '../../components/BaseModal.vue'
import { testI18n } from '../../test/i18n.js'

vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ path: '/branding', meta: { titleKey: 'nav.branding' } }),
}))

vi.mock('../../api/branding.js', () => ({
  getBranding: vi.fn(),
  updateBranding: vi.fn(),
  uploadLogo: vi.fn(),
  deleteLogo: vi.fn(),
  parseTheme: vi.fn(),
  previewBranding: vi.fn(),
}))

import { getBranding, updateBranding, uploadLogo, deleteLogo, parseTheme, previewBranding } from '../../api/branding.js'

const STORED = {
  app_name: 'Kanban',
  imprint_url: 'https://example.com/impressum',
  privacy_url: '',
  theme: { primary: '#0f6b5c', 'font-sans': 'Inter' },
  logo_url: '/t/acme/auth/logo?v=2',
  version: 2,
}

const attachTo = document.createElement('div')
document.body.appendChild(attachTo)

function field(label) {
  const l = Array.from(document.querySelectorAll('label')).find((x) => x.textContent.trim().startsWith(label))
  return l && document.getElementById(l.htmlFor)
}

async function setField(label, value) {
  const el = field(label)
  el.value = value
  el.dispatchEvent(new Event('input'))
  el.dispatchEvent(new Event('change'))
  await flushPromises()
}

function fieldError(label) {
  const el = field(label)
  const id = el?.getAttribute('aria-describedby')
  return id ? document.getElementById(id.split(' ').pop())?.textContent : ''
}

// German by default: the labels below are the German ones; 'en' for English.
async function mountView(locale = 'de', { tenant = 'acme' } = {}) {
  const wrapper = mount(BrandingView, {
    attachTo,
    global: {
      plugins: [
        createTestingPinia({ stubActions: false, initialState: { tenant: { selectedSlug: tenant } } }),
        testI18n(locale),
      ],
    },
  })
  await flushPromises()
  return wrapper
}

function axiosError(status, data) {
  return Object.assign(new Error('req'), { response: { status, data } })
}

describe('BrandingView', () => {
  let wrapper
  beforeEach(() => {
    vi.clearAllMocks()
    vi.useFakeTimers()
    getBranding.mockResolvedValue(structuredClone(STORED))
    previewBranding.mockResolvedValue('<html>preview</html>')
  })
  afterEach(() => {
    wrapper?.unmount()
    vi.useRealTimers()
  })

  it('offers every self-hosted font for body and headings', async () => {
    wrapper = await mountView()
    const options = (label) => Array.from(field(label).options).map((o) => o.value)
    expect(options('Überschrift')).toEqual(['', 'Inter', 'Nunito', 'Space Grotesk', 'IBM Plex Sans', 'Barlow', 'Barlow Condensed', 'system-ui'])
    // Barlow Condensed ships only bold: headings only
    expect(options('Schrift')).toEqual(['', 'Inter', 'Nunito', 'Space Grotesk', 'IBM Plex Sans', 'Barlow', 'system-ui'])
  })

  it('loads branding into the form', async () => {
    wrapper = await mountView()
    expect(field('App-Name').value).toBe('Kanban')
    expect(field('Primär').value).toBe('#0f6b5c')
    expect(field('Impressum').value).toBe('https://example.com/impressum')
    expect(wrapper.find('img[src="/t/acme/auth/logo?v=2"]').exists()).toBe(true)
  })

  it('saves only set roles', async () => {
    updateBranding.mockResolvedValue({ ...STORED })
    wrapper = await mountView()
    await wrapper.find('[data-test="save"]').trigger('click')
    await flushPromises()
    const body = updateBranding.mock.calls[0][0]
    expect(body.theme).toEqual({ primary: '#0f6b5c', 'font-sans': 'Inter' })
    expect(body.app_name).toBe('Kanban')
  })

  // The form has no fields for them, but PUT replaces every setting.
  it('keeps locale and terms_url on save', async () => {
    getBranding.mockResolvedValue({ ...STORED, locale: 'en', terms_url: 'https://example.com/terms' })
    updateBranding.mockResolvedValue({ ...STORED })
    wrapper = await mountView()
    await wrapper.find('[data-test="save"]').trigger('click')
    await flushPromises()
    const body = updateBranding.mock.calls[0][0]
    expect(body.locale).toBe('en')
    expect(body.terms_url).toBe('https://example.com/terms')
  })

  it('shows field errors from save', async () => {
    updateBranding.mockRejectedValue(axiosError(400, { error: 'invalid_request', fields: [{ field: 'theme.primary', message: 'Farbe ungültig' }] }))
    wrapper = await mountView()
    await wrapper.find('[data-test="save"]').trigger('click')
    await flushPromises()
    expect(fieldError('Primär')).toContain('Farbe ungültig')
  })

  it('shows warnings after save next to the form', async () => {
    updateBranding.mockResolvedValue({ ...STORED, warnings: ['Schrift DM Sans ist nicht verfügbar'] })
    wrapper = await mountView()
    const toast = useToastStore()
    await wrapper.find('[data-test="save"]').trigger('click')
    await flushPromises()
    expect(toast.add).toHaveBeenCalledWith('success', 'Branding gespeichert')
    expect(wrapper.find('[data-test="warnings"]').text()).toContain('DM Sans')
  })

  it('refreshes preview after edits (debounced)', async () => {
    wrapper = await mountView()
    vi.advanceTimersByTime(400)
    await flushPromises()
    previewBranding.mockClear()
    await setField('App-Name', 'A')
    await setField('App-Name', 'AB')
    expect(previewBranding).not.toHaveBeenCalled()
    vi.advanceTimersByTime(300)
    await flushPromises()
    expect(previewBranding).toHaveBeenCalledTimes(1)
    expect(previewBranding.mock.calls[0][0].app_name).toBe('AB')
    expect(wrapper.find('iframe').attributes('srcdoc')).toBe('<html>preview</html>')
    expect(wrapper.find('iframe').attributes('sandbox')).toBe('')
  })

  it('drops stale preview responses', async () => {
    wrapper = await mountView()
    let resolveFirst
    previewBranding.mockImplementationOnce(() => new Promise((r) => { resolveFirst = r }))
    previewBranding.mockResolvedValueOnce('<html>second</html>')
    await setField('App-Name', 'first')
    vi.advanceTimersByTime(300)
    await setField('App-Name', 'second')
    vi.advanceTimersByTime(300)
    await flushPromises()
    resolveFirst('<html>first</html>')
    await flushPromises()
    expect(wrapper.find('iframe').attributes('srcdoc')).toBe('<html>second</html>')
  })

  it('shows field error from preview without toast', async () => {
    wrapper = await mountView()
    vi.advanceTimersByTime(300)
    await flushPromises()
    const toast = useToastStore()
    previewBranding.mockRejectedValue(axiosError(400, { fields: [{ field: 'theme.primary', message: 'Farbe ungültig' }] }))
    await setField('Primär', 'red')
    vi.advanceTimersByTime(300)
    await flushPromises()
    expect(fieldError('Primär')).toContain('Farbe ungültig')
    expect(toast.add).not.toHaveBeenCalled()
    expect(wrapper.find('iframe').attributes('srcdoc')).toBe('<html>preview</html>')
  })

  it('fills roles from pasted theme without saving', async () => {
    parseTheme.mockResolvedValue({ roles: { primary: '#123456', bg: '#f6f5f1' }, unmapped: ['--color-ai'], warnings: [] })
    wrapper = await mountView()
    await wrapper.find('[data-test="paste-theme"]').trigger('click')
    await setField('@theme-Block', '--color-accent: #123456;')
    document.querySelector('[data-test="apply-theme"]').click()
    await flushPromises()
    expect(parseTheme).toHaveBeenCalledWith('--color-accent: #123456;')
    expect(field('Primär').value).toBe('#123456')
    expect(field('Hintergrund').value).toBe('#f6f5f1')
    expect(document.body.textContent).toContain('--color-ai')
    expect(updateBranding).not.toHaveBeenCalled()
  })

  it('uploads and removes logo', async () => {
    uploadLogo.mockResolvedValue({ logo_url: '/t/acme/auth/logo?v=3', version: 3 })
    wrapper = await mountView()
    const input = wrapper.find('input[type="file"]')
    const file = new File(['x'], 'logo.png', { type: 'image/png' })
    Object.defineProperty(input.element, 'files', { value: [file] })
    await input.trigger('change')
    await flushPromises()
    expect(uploadLogo).toHaveBeenCalledWith(file)
    expect(wrapper.find('img[src="/t/acme/auth/logo?v=3"]').exists()).toBe(true)
    deleteLogo.mockResolvedValue()
    await wrapper.find('[data-test="remove-logo"]').trigger('click')
    await flushPromises()
    expect(deleteLogo).toHaveBeenCalled()
    expect(wrapper.find('img[alt="Logo"]').exists()).toBe(false)
  })

  it('shows logo upload error', async () => {
    uploadLogo.mockRejectedValue(axiosError(413, { error: 'invalid_request', error_description: 'Logo ist größer als 200 KB' }))
    wrapper = await mountView()
    const toast = useToastStore()
    const input = wrapper.find('input[type="file"]')
    Object.defineProperty(input.element, 'files', { value: [new File(['x'], 'big.png', { type: 'image/png' })] })
    await input.trigger('change')
    await flushPromises()
    expect(toast.add).toHaveBeenCalledWith('error', expect.stringContaining('200 KB'))
    expect(wrapper.find('img[src="/t/acme/auth/logo?v=2"]').exists()).toBe(true)
  })

  describe('a logo upload that answers after a tenant switch', () => {
    let answer
    async function uploadThenSwitch() {
      uploadLogo.mockImplementation(() => new Promise((res, rej) => { answer = { res, rej } }))
      wrapper = await mountView()
      const input = wrapper.find('input[type="file"]')
      Object.defineProperty(input.element, 'files', { value: [new File(['x'], 'logo.png', { type: 'image/png' })] })
      await input.trigger('change')
      getBranding.mockResolvedValue({ ...structuredClone(STORED), logo_url: '/t/beta/auth/logo?v=7' })
      useTenantStore().selectedSlug = 'beta'
      await flushPromises()
      previewBranding.mockClear()
    }

    it("keeps the new tenant's logo", async () => {
      await uploadThenSwitch()
      answer.res({ logo_url: '/t/acme/auth/logo?v=3', version: 3 })
      await flushPromises()
      // A taken answer would refresh the preview at once, without the debounce.
      expect(previewBranding).not.toHaveBeenCalled()
      expect(wrapper.find('img[src="/t/beta/auth/logo?v=7"]').exists()).toBe(true)
      expect(wrapper.find('img[src="/t/acme/auth/logo?v=3"]').exists()).toBe(false)
    })

    it('shows no toast when it fails', async () => {
      await uploadThenSwitch()
      answer.rej(axiosError(413, { error: 'invalid_request', error_description: 'Logo ist größer als 200 KB' }))
      await flushPromises()
      expect(useToastStore().add).not.toHaveBeenCalled()
      expect(wrapper.find('img[src="/t/beta/auth/logo?v=7"]').exists()).toBe(true)
    })
  })

  it('reloads on tenant switch', async () => {
    wrapper = await mountView()
    expect(getBranding).toHaveBeenCalledTimes(1)
    useTenantStore().selectedSlug = 'beta'
    await flushPromises()
    expect(getBranding).toHaveBeenCalledTimes(2)
  })

  it('never renders logo via v-html', () => {
    const src = readFileSync(resolve(__dirname, '../BrandingView.vue'), 'utf8')
    expect(src).not.toContain('v-html')
  })

  it('drops a preview of the old tenant after a switch', async () => {
    wrapper = await mountView()
    vi.advanceTimersByTime(300)
    await flushPromises()
    let resolveOld
    previewBranding.mockImplementationOnce(() => new Promise((r) => { resolveOld = r }))
    await setField('App-Name', 'A-unsaved')
    vi.advanceTimersByTime(300)
    await flushPromises()
    let resolveLoad
    getBranding.mockImplementationOnce(() => new Promise((r) => { resolveLoad = r }))
    previewBranding.mockClear()
    useTenantStore().selectedSlug = 'beta'
    await flushPromises()
    resolveOld('<html>tenant A</html>')
    await flushPromises()
    expect(wrapper.find('iframe').attributes('srcdoc') || '').not.toContain('tenant A')
    expect(previewBranding).not.toHaveBeenCalled()
    resolveLoad({ ...STORED, app_name: 'Beta' })
    await flushPromises()
  })

  it('does not save after a failed load', async () => {
    wrapper = await mountView()
    await setField('App-Name', 'A-unsaved')
    getBranding.mockRejectedValueOnce(axiosError(500, {}))
    useTenantStore().selectedSlug = 'beta'
    await flushPromises()
    expect(wrapper.find('[data-test="save"]').attributes('disabled')).toBeDefined()
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(updateBranding).not.toHaveBeenCalled()
  })
  it('renders its own page header with the route title and the intro as context', async () => {
    wrapper = await mountView('en')
    const header = wrapper.findComponent(PageHeader)
    expect(header.props('title')).toBe('Branding')
    expect(header.props('context')).toContain('Empty fields use the default.')
  })

  it('names the tenant being edited in the header context, in English', async () => {
    wrapper = await mountView('en')
    expect(wrapper.findComponent(PageHeader).props('context')).toMatch(/^How the sign-in pages of acme look:/)
  })

  it('names the tenant being edited in the header context, in German', async () => {
    wrapper = await mountView('de')
    expect(wrapper.findComponent(PageHeader).props('context')).toMatch(/^So sehen die Anmeldeseiten von acme aus:/)
  })

  it('follows a tenant switch in the header context', async () => {
    wrapper = await mountView('en')
    useTenantStore().selectedSlug = 'beta'
    await flushPromises()
    expect(wrapper.findComponent(PageHeader).props('context')).toContain('of beta look')
  })

  it('leaves the header context empty without a current tenant', async () => {
    wrapper = await mountView('en', { tenant: null })
    expect(wrapper.findComponent(PageHeader).props('context')).toBe('')
  })

  it('groups the form by hairlines, without a card', async () => {
    wrapper = await mountView('en')
    const headings = wrapper.findAll('form section h2').map((h) => h.text())
    expect(headings).toEqual(['App', 'Logo', 'Colors', 'Shape'])
    for (const s of wrapper.findAll('form section')) expect(s.classes()).toContain('border-t')
    expect(wrapper.html()).not.toMatch(/rounded-xl|shadow-sm|bg-white|text-slate|text-blue|bg-amber/)
  })

  it('keeps the tenant theme in the preview: the hosted page as sent, sandboxed, no admin theme on the frame', async () => {
    previewBranding.mockResolvedValue('<html><style>:root{--color-primary:#0f6b5c}</style>tenant</html>')
    wrapper = await mountView('en')
    await setField('Primary', '#0f6b5c')
    vi.advanceTimersByTime(300)
    await flushPromises()
    const frame = wrapper.find('iframe')
    expect(previewBranding.mock.calls.at(-1)[0].theme.primary).toBe('#0f6b5c')
    expect(frame.attributes('srcdoc')).toBe('<html><style>:root{--color-primary:#0f6b5c}</style>tenant</html>')
    expect(frame.attributes('sandbox')).toBe('')
    expect(frame.attributes('title')).toBe('Preview of the sign-in page')
    // The admin tokens stop at the frame: no theme scope and no token colour on it.
    expect(frame.attributes('data-theme')).toBeUndefined()
    expect(frame.classes().filter((c) => /^(bg|text|scheme)-/.test(c))).toEqual([])
  })

  it('labels the colour pickers after their role', async () => {
    wrapper = await mountView('en')
    const pickers = wrapper.findAll('input[type="color"]')
    expect(pickers).toHaveLength(8)
    expect(pickers[0].attributes('aria-label')).toBe('Choose Primary')
    await pickers[2].setValue('#f6f5f1')
    expect(field('Background').value).toBe('#f6f5f1')
  })

  it('names the default font option in the admin language', async () => {
    wrapper = await mountView('en')
    const labels = Array.from(field('Heading font').options).map((o) => o.textContent.trim())
    expect(labels[0]).toBe('Default')
    expect(labels.at(-1)).toBe('System font')
  })

  it('opens "@theme einfügen" in a dialog that closes through its button', async () => {
    wrapper = await mountView()
    await wrapper.find('[data-test="paste-theme"]').trigger('click')
    const dialog = wrapper.findAllComponents(BaseModal).find((m) => m.props('title') === '@theme einfügen')
    expect(dialog.props('show')).toBe(true)
    expect(dialog.props('persistent')).toBe(false)
    Array.from(document.querySelectorAll('button')).find((b) => b.textContent.trim() === 'Fertig').click()
    await flushPromises()
    expect(dialog.props('show')).toBe(false)
  })

  it('reports the pasted result in English', async () => {
    parseTheme.mockResolvedValue({ roles: { primary: '#123456' }, unmapped: ['--color-ai'], warnings: [] })
    wrapper = await mountView('en')
    await wrapper.find('[data-test="paste-theme"]').trigger('click')
    await setField('@theme block', '--color-accent: #123456;')
    document.querySelector('[data-test="apply-theme"]').click()
    await flushPromises()
    expect(document.body.textContent).toContain('1 role applied. Nothing is saved until you click “Save”.')
    expect(document.body.textContent).toContain('Ignored: --color-ai')
  })

  it('shows save warnings with the warning tone and an icon', async () => {
    updateBranding.mockResolvedValue({ ...STORED, warnings: ['Font DM Sans is not available'] })
    wrapper = await mountView('en')
    await wrapper.find('[data-test="save"]').trigger('click')
    await flushPromises()
    const box = wrapper.find('[data-test="warnings"]')
    expect(box.classes().join(' ')).toMatch(/border-warning/)
    expect(box.find('svg').exists()).toBe(true)
    expect(useToastStore().add).toHaveBeenCalledWith('success', 'Branding saved')
  })

  it('speaks English', async () => {
    wrapper = await mountView('en')
    for (const label of ['App name', 'Imprint', 'Privacy', 'Primary', 'Radius', 'Body font', 'Heading font']) {
      expect(field(label), label).toBeTruthy()
    }
    expect(wrapper.find('[data-test="save"]').text()).toBe('Save')
    expect(wrapper.find('[data-test="paste-theme"]').text()).toBe('Paste @theme')
  })
})
