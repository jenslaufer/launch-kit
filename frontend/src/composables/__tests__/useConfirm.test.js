import { describe, it, expect, beforeEach } from 'vitest'

describe('useConfirm', () => {
  let useConfirm

  beforeEach(async () => {
    vi.resetModules()
    const mod = await import('../useConfirm.js')
    useConfirm = mod.useConfirm
  })

  it('returns expected interface', () => {
    const { visible, title, description, confirm, onConfirm, onCancel } = useConfirm()
    expect(visible.value).toBe(false)
    expect(title.value).toBe('')
    expect(description.value).toBe('')
    expect(typeof confirm).toBe('function')
    expect(typeof onConfirm).toBe('function')
    expect(typeof onCancel).toBe('function')
  })

  it('confirm() sets visible, title, and description', () => {
    const { visible, title, description, confirm } = useConfirm()
    confirm({ title: 'Delete?', description: 'This cannot be undone' })
    expect(visible.value).toBe(true)
    expect(title.value).toBe('Delete?')
    expect(description.value).toBe('This cannot be undone')
  })

  // Empty title and label leave the wording to ConfirmDialog, which shows
  // the translated "Confirm" and "Delete".
  it('confirm() leaves title and description empty when not given', () => {
    const { title, description, confirm } = useConfirm()
    confirm({})
    expect(title.value).toBe('')
    expect(description.value).toBe('')
  })

  it('confirm() takes a cancel label and leaves it empty when not given', () => {
    const { cancelLabel, confirm } = useConfirm()
    confirm({ title: 'Leave?', cancelLabel: 'Keep editing' })
    expect(cancelLabel.value).toBe('Keep editing')
    confirm({ title: 'Delete?' })
    expect(cancelLabel.value).toBe('')
  })

  it('onConfirm() resolves promise with true and hides dialog', async () => {
    const { visible, confirm, onConfirm } = useConfirm()
    const promise = confirm({ title: 'Sure?' })
    onConfirm()
    const result = await promise
    expect(result).toBe(true)
    expect(visible.value).toBe(false)
  })

  it('onCancel() resolves promise with false and hides dialog', async () => {
    const { visible, confirm, onCancel } = useConfirm()
    const promise = confirm({ title: 'Sure?' })
    onCancel()
    const result = await promise
    expect(result).toBe(false)
    expect(visible.value).toBe(false)
  })

  it('multiple confirm calls work correctly', async () => {
    const { confirm, onConfirm, onCancel } = useConfirm()

    const p1 = confirm({ title: 'First' })
    onCancel()
    expect(await p1).toBe(false)

    const p2 = confirm({ title: 'Second' })
    onConfirm()
    expect(await p2).toBe(true)
  })

  it('confirm() defaults to the danger variant and leaves the label to the dialog', () => {
    const { confirm, confirmLabel, variant } = useConfirm()
    confirm({ title: 'Delete?' })
    expect(confirmLabel.value).toBe('')
    expect(variant.value).toBe('danger')
  })

  it('confirm() passes through a custom label and variant', () => {
    const { confirm, confirmLabel, variant } = useConfirm()
    confirm({ title: 'Send?', confirmLabel: 'Send', variant: 'primary' })
    expect(confirmLabel.value).toBe('Send')
    expect(variant.value).toBe('primary')
  })

  it('a second confirm() resolves the first as false (no hung promise)', async () => {
    const { confirm, onConfirm } = useConfirm()

    const p1 = confirm({ title: 'First' })
    // Open a second dialog while the first is still pending.
    const p2 = confirm({ title: 'Second' })

    // The first promise must settle to false instead of hanging forever.
    expect(await p1).toBe(false)

    onConfirm()
    expect(await p2).toBe(true)
  })

  it('cancelPending() resolves an open confirm as false and hides it', async () => {
    const { visible, confirm, cancelPending } = useConfirm()

    const p = confirm({ title: 'Pending' })
    cancelPending()

    expect(await p).toBe(false)
    expect(visible.value).toBe(false)
  })
})
