// Icon button in a table row: faint until the row is hovered or focused.
// Desktop only; phones and touch screens reach the same actions through
// RowMenu. Used by every list view with row actions: Users, Clients, Segments,
// Contacts, Mails, Campaigns, Flows and Tenants.
export function rowActionClasses(danger = false) {
  return [
    'grid size-9 place-items-center rounded-(--radius) text-border-strong transition-colors duration-150',
    'group-hover:text-muted group-focus-within:text-muted motion-reduce:transition-none',
    'focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link',
    danger ? 'hover:text-danger' : 'hover:text-text',
  ]
}
