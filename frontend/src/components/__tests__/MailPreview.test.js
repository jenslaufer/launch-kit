import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import MailPreview from '../MailPreview.vue'
import { testI18n } from '../../test/i18n.js'

const MAIL = {
  subject: 'Welcome Email',
  from_name: 'Example Shop',
  from_email: 'hello@example.org',
  html_body: '<p>Hello!</p><script>parent.document.title = "pwned"</script>',
}

const mountPreview = (mail = MAIL, locale) =>
  mount(MailPreview, { props: { mail }, global: { plugins: locale ? [testI18n(locale)] : [] } })

describe('MailPreview', () => {
  it('shows sender and subject above the mail', () => {
    const rows = mountPreview().findAll('dt').map((dt) => [dt.text(), dt.element.nextElementSibling.textContent])
    expect(rows).toEqual([
      ['From', 'Example Shop <hello@example.org>'],
      ['Subject', 'Welcome Email'],
    ])
  })

  it('shows only the address when the sender has no name', () => {
    const wrapper = mountPreview({ ...MAIL, from_name: '' })
    expect(wrapper.find('dd').text()).toBe('hello@example.org')
  })

  it('renders the tenant HTML in an iframe with exactly sandbox=""', () => {
    const frame = mountPreview().find('iframe')
    // No allow-same-origin, no allow-scripts: the mail never shares the admin origin.
    expect(frame.attributes('sandbox')).toBe('')
    expect(frame.attributes('srcdoc')).toBe(MAIL.html_body)
    expect(frame.attributes('title')).toBe('Mail preview: Welcome Email')
  })

  it('keeps the mail light in both themes with a fixed height', () => {
    const frame = mountPreview().find('iframe')
    expect(frame.classes()).toEqual(expect.arrayContaining(['scheme-light', 'bg-[Canvas]', 'h-[32rem]']))
  })

  it('speaks German', () => {
    const wrapper = mountPreview(MAIL, 'de')
    expect(wrapper.findAll('dt').map((dt) => dt.text())).toEqual(['Von', 'Betreff'])
    expect(wrapper.find('iframe').attributes('title')).toBe('Mail-Vorschau: Welcome Email')
  })
})
