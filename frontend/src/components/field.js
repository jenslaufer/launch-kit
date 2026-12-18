// Shared look of BaseInput, BaseSelect and BaseTextarea:
// strong border, focus halo, danger border on error. The in-data-[preview=…]
// variants let the styleguide pin the hover and focus states.
export function fieldClasses(error) {
  return [
    'block w-full rounded-(--radius) border bg-surface text-text placeholder:text-muted',
    'transition-[border-color,box-shadow] duration-150 motion-reduce:transition-none',
    'focus:outline-hidden focus:ring-3 in-data-[preview=focus]:ring-3',
    'disabled:cursor-not-allowed disabled:border-border disabled:bg-bg disabled:text-muted',
    error
      ? 'border-danger ring-danger/20'
      : 'border-border-strong ring-ring enabled:hover:border-muted in-data-[preview=hover]:border-muted focus:border-primary in-data-[preview=focus]:border-primary',
  ]
}
