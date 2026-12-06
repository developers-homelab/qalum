/** Keep Tab within a modal; Escape retains the native dialog behavior. */
export function trapDialogTab(event: KeyboardEvent) {
  if (event.key !== 'Tab') return
  const dialog = event.currentTarget as HTMLDialogElement
  const items = [...dialog.querySelectorAll<HTMLElement>('a[href],button,input,select,textarea,[tabindex]')]
    .filter((item) => item.tabIndex >= 0 && !item.matches(':disabled') && item.getClientRects().length > 0)
    .filter((item) => !(item instanceof HTMLInputElement && item.type === 'radio') || item.checked ||
      ![...dialog.querySelectorAll<HTMLInputElement>('input[type="radio"]')].some((radio) => radio.name === item.name && radio.checked))
  const first = items[0], last = items.at(-1)
  if (!first || !last) return
  if (event.shiftKey && (document.activeElement === first || !dialog.contains(document.activeElement))) {
    event.preventDefault(); last.focus()
  } else if (!event.shiftKey && (document.activeElement === last || !dialog.contains(document.activeElement))) {
    event.preventDefault(); first.focus()
  }
}
