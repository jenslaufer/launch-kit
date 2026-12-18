import { describe, it, expect } from 'vitest'
import { rowActionClasses } from '../rowAction.js'

describe('rowActionClasses', () => {
  it('is a 36px target that stays faint until its row is hovered or focused', () => {
    const classes = rowActionClasses().join(' ')
    expect(classes).toContain('size-9')
    expect(classes).toContain('text-border-strong')
    expect(classes).toContain('group-hover:text-muted')
    expect(classes).toContain('group-focus-within:text-muted')
    expect(classes).toContain('focus-visible:outline-2')
  })

  it('turns danger on hover only for a destructive action', () => {
    expect(rowActionClasses(true)).toContain('hover:text-danger')
    expect(rowActionClasses()).toContain('hover:text-text')
    expect(rowActionClasses()).not.toContain('hover:text-danger')
  })
})
