import { RefObject, useEffect, useRef } from 'react'

const focusable = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
  '[contenteditable="true"]',
].join(', ')

/**
 * Keeps the keyboard inside an open dialog: focus moves in (to an element
 * marked data-autofocus, else the first field, else the first control), Tab
 * and Shift+Tab wrap around, Escape closes, and on close focus goes back to
 * whatever opened the dialog.
 */
export function useDialogFocus(ref: RefObject<HTMLElement | null>, onClose?: () => void, active = true) {
  const close = useRef(onClose)
  close.current = onClose
  // Who opened the dialog, read while rendering: a field with autoFocus takes
  // the focus during the commit, before any effect could see the opener.
  const opener = useRef<HTMLElement | null>(null)
  const wasActive = useRef(false)
  if (active && !wasActive.current && typeof document !== 'undefined') {
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
  }
  wasActive.current = active

  useEffect(() => {
    const root = ref.current
    if (!active || !root) return
    const back = opener.current
    const items = () => Array.from(root.querySelectorAll<HTMLElement>(focusable)).filter((el) => el.getClientRects().length > 0)

    if (!root.contains(document.activeElement)) {
      const list = items()
      const first = root.querySelector<HTMLElement>('[data-autofocus]') || list.find((el) => el.matches('input, select, textarea')) || list[0]
      if (first) {
        first.focus({ preventScroll: true })
      } else {
        if (!root.hasAttribute('tabindex')) root.setAttribute('tabindex', '-1')
        root.focus({ preventScroll: true })
      }
    }

    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && close.current) {
        e.stopPropagation()
        close.current()
        return
      }
      if (e.key !== 'Tab') return
      const list = items()
      if (list.length === 0) {
        e.preventDefault()
        return
      }
      const first = list[0]
      const last = list[list.length - 1]
      const inside = root.contains(document.activeElement)
      if (e.shiftKey && (!inside || document.activeElement === first)) {
        e.preventDefault()
        last.focus()
      } else if (!e.shiftKey && (!inside || document.activeElement === last)) {
        e.preventDefault()
        first.focus()
      }
    }
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('keydown', onKey)
      if (back && back.isConnected && !root.contains(back)) back.focus({ preventScroll: true })
    }
  }, [ref, active])
}
