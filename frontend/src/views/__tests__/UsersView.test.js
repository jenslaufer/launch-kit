import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import UsersView from '../UsersView.vue'
import AdminTable from '../../components/AdminTable.vue'
import EmptyState from '../../components/EmptyState.vue'
import PageHeader from '../../components/PageHeader.vue'
import RowMenu from '../../components/RowMenu.vue'
import RoleBadge from '../../components/RoleBadge.vue'
import { useToastStore } from '../../stores/toast.js'
import { useTenantStore } from '../../stores/tenant.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/users.js', () => ({
  getUsers: vi.fn(),
  updateUser: vi.fn(),
  deleteUser: vi.fn(),
}))

const mockConfirm = vi.fn().mockResolvedValue(true)

vi.mock('../../composables/useConfirm.js', () => ({
  useConfirm: () => ({
    confirm: mockConfirm,
  }),
}))

vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ path: '/users', meta: { titleKey: 'nav.users' } }),
}))

import { getUsers, updateUser, deleteUser } from '../../api/users.js'

function deferred() {
  let resolve
  const promise = new Promise((res) => {
    resolve = res
  })
  return { promise, resolve }
}

const USERS = [
  { id: '1', email: 'alice@example.org', name: 'Alice', role: 'admin', created_at: '2024-01-01T00:00:00Z' },
  { id: '2', email: 'bob@example.org', name: 'Bob', role: 'user', created_at: '2024-02-01T00:00:00Z' },
  { id: '3', email: 'carol@example.de', name: 'Carol', role: 'user', created_at: '2024-03-01T00:00:00Z' },
]

let wrapper
let pinia

function mountUsers(locale) {
  pinia = createTestingPinia({ createSpy: vi.fn, initialState: { tenant: { selectedSlug: 'acme' } } })
  wrapper = mount(UsersView, {
    global: { plugins: [pinia, ...(locale ? [testI18n(locale)] : [])] },
    attachTo: document.body,
  })
  return wrapper
}

const row = (email) => wrapper.findAll('tbody tr').find((tr) => tr.text().includes(email))
const nameCell = (email) => row(email).findAll('td')[1]
const roleButton = (email) => row(email).find('[data-testid="role-btn"]')
const roleMenu = (email) => row(email).find('[role="menu"]')
const search = (q) => wrapper.find('input[type="search"]').setValue(q)

describe('UsersView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getUsers.mockResolvedValue(structuredClone(USERS))
    mockConfirm.mockResolvedValue(true)
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('renders its own page header with the route title and the tenant', async () => {
    mountUsers()
    await flushPromises()
    const header = wrapper.findComponent(PageHeader)
    expect(header.find('h1').text()).toBe('Users')
    expect(header.props('context')).toContain('acme')
  })

  it('offers no "create user" action', async () => {
    mountUsers()
    await flushPromises()
    expect(wrapper.find('[data-actions]').exists()).toBe(false)
    expect(wrapper.findAll('button').some((b) => /new|add|create/i.test(b.text()))).toBe(false)
  })

  it('renders user list from API', async () => {
    mountUsers()
    await flushPromises()
    expect(wrapper.text()).toContain('alice@example.org')
    expect(wrapper.text()).toContain('bob@example.org')
    expect(wrapper.text()).toContain('carol@example.de')
  })

  it('marks the cells for the phone layout: e-mail as title, name and role as meta, actions', async () => {
    mountUsers()
    await flushPromises()
    const cells = row('alice@example.org').findAll('td')
    expect(cells[0].attributes('data-phone')).toBe('title')
    expect(cells[0].text()).toBe('alice@example.org')
    expect(row('alice@example.org').findAll('[data-phone="meta"]').map((c) => c.text())).toEqual(['Alice', 'admin'])
    expect(cells.at(-1).attributes('data-phone')).toBe('actions')
    expect(row('alice@example.org').findComponent(RoleBadge).props('role')).toBe('admin')
  })

  it('formats the created date in the active language', async () => {
    mountUsers('de')
    await flushPromises()
    expect(row('alice@example.org').text()).toContain('01.01.2024')
  })

  describe('search', () => {
    it('filters users by email', async () => {
      mountUsers()
      await flushPromises()
      await search('alice')
      expect(wrapper.text()).toContain('alice@example.org')
      expect(wrapper.text()).not.toContain('bob@example.org')
    })

    it('filters users by name', async () => {
      mountUsers()
      await flushPromises()
      await search('Carol')
      expect(wrapper.text()).toContain('carol@example.de')
      expect(wrapper.text()).not.toContain('alice@example.org')
    })

    it('is case-insensitive', async () => {
      mountUsers()
      await flushPromises()
      await search('BOB')
      expect(wrapper.text()).toContain('bob@example.org')
    })

    it('has an accessible name and keeps today\'s placeholder', async () => {
      mountUsers()
      await flushPromises()
      const input = wrapper.find('input[type="search"]')
      expect(input.attributes('aria-label')).toBe('Search users')
      expect(input.attributes('placeholder')).toBe('Search users...')
    })

    it('shows one "no results" line without a hit, not the empty state and no table', async () => {
      mountUsers()
      await flushPromises()
      await search('nobody-here')
      const line = wrapper.find('[data-testid="no-results"]')
      expect(line.text()).toContain('No users found')
      expect(line.text()).toContain('nobody-here')
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
      expect(wrapper.find('table').exists()).toBe(false)
    })
  })

  describe('inline name edit', () => {
    it('one click on the name opens an input with the current name', async () => {
      mountUsers()
      await flushPromises()
      await nameCell('bob@example.org').trigger('click')
      const input = nameCell('bob@example.org').find('input')
      expect(input.element.value).toBe('Bob')
      expect(input.attributes('aria-label')).toBe('Name of bob@example.org')
      expect(document.activeElement).toBe(input.element)
    })

    it('the name is a button, so the keyboard reaches the edit', async () => {
      mountUsers()
      await flushPromises()
      const button = nameCell('bob@example.org').find('button')
      expect(button.attributes('aria-label')).toBe('Edit name of bob@example.org: Bob')
      await button.trigger('click')
      expect(nameCell('bob@example.org').find('input').exists()).toBe(true)
    })

    it('Enter saves the new name with the role and updates the row', async () => {
      updateUser.mockResolvedValue({ ...USERS[1], name: 'Robert' })
      mountUsers()
      await flushPromises()
      await nameCell('bob@example.org').trigger('click')
      const input = nameCell('bob@example.org').find('input')
      await input.setValue('  Robert ')
      await input.trigger('keydown', { key: 'Enter' })
      await flushPromises()

      expect(updateUser).toHaveBeenCalledWith('2', { name: 'Robert', role: 'user' })
      expect(nameCell('bob@example.org').text()).toBe('Robert')
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Name updated')
    })

    it('blur saves too', async () => {
      updateUser.mockResolvedValue({ ...USERS[1], name: 'Robert' })
      mountUsers()
      await flushPromises()
      await nameCell('bob@example.org').trigger('click')
      const input = nameCell('bob@example.org').find('input')
      await input.setValue('Robert')
      await input.trigger('blur')
      await flushPromises()
      expect(updateUser).toHaveBeenCalledTimes(1)
    })

    it('Escape cancels without a request', async () => {
      mountUsers()
      await flushPromises()
      await nameCell('bob@example.org').trigger('click')
      const input = nameCell('bob@example.org').find('input')
      await input.setValue('Not saved')
      await input.trigger('keydown', { key: 'Escape' })
      await flushPromises()

      expect(updateUser).not.toHaveBeenCalled()
      expect(nameCell('bob@example.org').find('input').exists()).toBe(false)
      expect(nameCell('bob@example.org').text()).toBe('Bob')
    })

    it('an empty or unchanged name sends nothing', async () => {
      mountUsers()
      await flushPromises()
      for (const value of ['   ', 'Bob']) {
        await nameCell('bob@example.org').trigger('click')
        const input = nameCell('bob@example.org').find('input')
        await input.setValue(value)
        await input.trigger('keydown', { key: 'Enter' })
        await flushPromises()
      }
      expect(updateUser).not.toHaveBeenCalled()
    })

    it('a failed save toasts and keeps the old name', async () => {
      updateUser.mockRejectedValue(new Error('boom'))
      mountUsers()
      await flushPromises()
      await nameCell('bob@example.org').trigger('click')
      const input = nameCell('bob@example.org').find('input')
      await input.setValue('Robert')
      await input.trigger('keydown', { key: 'Enter' })
      await flushPromises()
      expect(nameCell('bob@example.org').text()).toBe('Bob')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to update name')
    })

    it('shows a dash for a user without a name', async () => {
      getUsers.mockResolvedValue([{ ...USERS[0], name: '' }])
      mountUsers()
      await flushPromises()
      expect(nameCell('alice@example.org').text()).toBe('—')
    })
  })

  describe('role dropdown', () => {
    it('two clicks change the role: the Role button, then the role', async () => {
      updateUser.mockResolvedValue({ ...USERS[1], role: 'admin' })
      mountUsers()
      await flushPromises()

      await roleButton('bob@example.org').trigger('click')
      const items = roleMenu('bob@example.org').findAll('[role="menuitemradio"]')
      expect(items.map((i) => [i.text(), i.attributes('aria-checked')])).toEqual([
        ['user', 'true'],
        ['admin', 'false'],
      ])
      await items[1].trigger('click')
      await flushPromises()

      expect(updateUser).toHaveBeenCalledWith('2', { role: 'admin' })
      expect(roleMenu('bob@example.org').exists()).toBe(false)
      expect(row('bob@example.org').findComponent(RoleBadge).props('role')).toBe('admin')
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Role updated to admin')
    })

    it('names the button after the user and reports its state', async () => {
      mountUsers()
      await flushPromises()
      const button = roleButton('bob@example.org')
      expect(button.text()).toBe('Role')
      expect(button.attributes('aria-label')).toBe('Change role of bob@example.org')
      expect(button.attributes('aria-haspopup')).toBe('menu')
      expect(button.attributes('aria-expanded')).toBe('false')
      await button.trigger('click')
      expect(button.attributes('aria-expanded')).toBe('true')
    })

    it('choosing the current role sends nothing', async () => {
      mountUsers()
      await flushPromises()
      await roleButton('bob@example.org').trigger('click')
      await roleMenu('bob@example.org').findAll('[role="menuitemradio"]')[0].trigger('click')
      await flushPromises()
      expect(updateUser).not.toHaveBeenCalled()
    })

    it('Escape closes the dropdown and returns focus to its button', async () => {
      mountUsers()
      await flushPromises()
      await roleButton('bob@example.org').trigger('click')
      await roleMenu('bob@example.org').trigger('keydown', { key: 'Escape' })
      expect(roleMenu('bob@example.org').exists()).toBe(false)
      expect(document.activeElement).toBe(roleButton('bob@example.org').element)
    })

    it('a failed change toasts and keeps the role', async () => {
      updateUser.mockRejectedValue(new Error('boom'))
      mountUsers()
      await flushPromises()
      await roleButton('bob@example.org').trigger('click')
      await roleMenu('bob@example.org').findAll('[role="menuitemradio"]')[1].trigger('click')
      await flushPromises()
      expect(row('bob@example.org').findComponent(RoleBadge).props('role')).toBe('user')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to update role')
    })

    it('escapes the table: the table does not clip, the last row opens upwards', async () => {
      mountUsers()
      await flushPromises()
      expect(wrapper.findComponent(AdminTable).props('overflowHidden')).toBe(false)
      await roleButton('carol@example.de').trigger('click')
      expect(roleMenu('carol@example.de').classes()).toContain('bottom-full')
      await roleButton('alice@example.org').trigger('click')
      expect(roleMenu('alice@example.org').classes()).not.toContain('bottom-full')
    })

    it('uses token colours only', async () => {
      mountUsers()
      await flushPromises()
      await roleButton('bob@example.org').trigger('click')
      expect(roleMenu('bob@example.org').classes()).toEqual(expect.arrayContaining(['bg-surface', 'border-border']))
    })
  })

  describe('row actions', () => {
    it('hides the inline actions where the row menu shows', async () => {
      mountUsers()
      await flushPromises()
      const inline = roleButton('alice@example.org').element.closest('[data-inline-actions]')
      expect(inline.className).toContain('@max-3xl:hidden')
      expect(inline.className).toContain('[@media(hover:none)]:hidden')
      expect(inline.contains(row('alice@example.org').find('[data-testid="delete-btn"]').element)).toBe(true)
    })

    it('the row menu offers the other role and delete, named after the user', async () => {
      mountUsers()
      await flushPromises()
      const menu = row('bob@example.org').findComponent(RowMenu)
      expect(menu.props('label')).toBe('Actions for bob@example.org')
      expect(menu.props('items').map((i) => [i.label, Boolean(i.danger)])).toEqual([
        ['Change role to admin', false],
        ['Delete', true],
      ])
    })

    it('the row menu role item changes the role in two taps', async () => {
      updateUser.mockResolvedValue({ ...USERS[0], role: 'user' })
      mountUsers()
      await flushPromises()
      row('alice@example.org').findComponent(RowMenu).props('items')[0].onSelect()
      await flushPromises()
      expect(updateUser).toHaveBeenCalledWith('1', { role: 'user' })
    })

    it('the row menu delete item deletes after confirmation', async () => {
      deleteUser.mockResolvedValue()
      mountUsers()
      await flushPromises()
      row('carol@example.de').findComponent(RowMenu).props('items')[1].onSelect()
      await flushPromises()
      expect(deleteUser).toHaveBeenCalledWith('3')
      expect(wrapper.text()).not.toContain('carol@example.de')
    })

    it('names the delete button after the user', async () => {
      mountUsers()
      await flushPromises()
      expect(row('alice@example.org').find('[data-testid="delete-btn"]').attributes('aria-label')).toBe(
        'Delete alice@example.org',
      )
    })

    it('delete asks for confirmation and removes the user', async () => {
      deleteUser.mockResolvedValue()
      mountUsers()
      await flushPromises()
      await row('alice@example.org').find('[data-testid="delete-btn"]').trigger('click')
      await flushPromises()

      expect(mockConfirm).toHaveBeenCalledWith({
        title: 'Delete alice@example.org?',
        description: 'This action cannot be undone.',
      })
      expect(wrapper.text()).not.toContain('alice@example.org')
      expect(wrapper.text()).toContain('bob@example.org')
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'User deleted')
    })

    it('keeps the user when the confirmation is cancelled', async () => {
      mockConfirm.mockResolvedValue(false)
      mountUsers()
      await flushPromises()
      await row('alice@example.org').find('[data-testid="delete-btn"]').trigger('click')
      await flushPromises()
      expect(deleteUser).not.toHaveBeenCalled()
      expect(wrapper.text()).toContain('alice@example.org')
    })

    it('keeps the user when deleting fails', async () => {
      deleteUser.mockRejectedValue(new Error('boom'))
      mountUsers()
      await flushPromises()
      await row('alice@example.org').find('[data-testid="delete-btn"]').trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain('alice@example.org')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to delete user')
    })
  })

  describe('loading, empty and error', () => {
    it('shows skeleton loading state before data arrives', () => {
      getUsers.mockReturnValue(new Promise(() => {}))
      mountUsers()
      expect(wrapper.findComponent(AdminTable).props('loading')).toBe(true)
      expect(wrapper.find('.animate-pulse').exists()).toBe(true)
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
    })

    it('shows an empty state and no search when the tenant has no users', async () => {
      getUsers.mockResolvedValue([])
      mountUsers()
      await flushPromises()
      expect(wrapper.findComponent(EmptyState).find('h2').text()).toBe('No users yet')
      expect(wrapper.find('table').exists()).toBe(false)
      expect(wrapper.find('input[type="search"]').exists()).toBe(false)
    })

    it('shows an error with a retry, not the empty state, when the list fails to load', async () => {
      getUsers.mockRejectedValueOnce(new Error('Network error'))
      mountUsers()
      await flushPromises()

      const alert = wrapper.find('[role="alert"]')
      expect(alert.text()).toContain('Users could not be loaded.')
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
      expect(wrapper.find('table').exists()).toBe(false)
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to load users')

      await alert.find('button').trigger('click')
      await flushPromises()
      expect(getUsers).toHaveBeenCalledTimes(2)
      expect(wrapper.find('[role="alert"]').exists()).toBe(false)
      expect(wrapper.text()).toContain('alice@example.org')
    })
  })

  it('after a fast tenant switch, the stale in-flight response is ignored (last-wins)', async () => {
    const tenantA = deferred()
    const tenantB = deferred()
    getUsers.mockReturnValueOnce(tenantA.promise).mockReturnValueOnce(tenantB.promise)

    mountUsers()
    const tenant = useTenantStore(pinia)

    // Switch tenants while the first load is still in flight.
    tenant.selectedSlug = 'tenant-b'
    await flushPromises()
    expect(getUsers).toHaveBeenCalledTimes(2)

    // The new tenant's response arrives first...
    tenantB.resolve([
      { id: 'b1', email: 'bravo@example.org', name: 'Bravo', role: 'user', created_at: '2024-01-01T00:00:00Z' },
    ])
    await flushPromises()
    // ...then the OLD tenant's response resolves late and must be dropped.
    tenantA.resolve([
      { id: 'a1', email: 'alpha@example.de', name: 'Alpha', role: 'user', created_at: '2024-01-01T00:00:00Z' },
    ])
    await flushPromises()

    expect(wrapper.text()).toContain('bravo@example.org')
    expect(wrapper.text()).not.toContain('alpha@example.de')
  })

  it('speaks German', async () => {
    mountUsers('de')
    await flushPromises()
    expect(wrapper.find('h1').text()).toBe('Benutzer')
    expect(wrapper.find('th').text()).toBe('E-Mail')
    expect(roleButton('bob@example.org').text()).toBe('Rolle')
    expect(row('bob@example.org').findComponent(RowMenu).props('items')[0].label).toBe('Rolle auf admin setzen')
  })
})
