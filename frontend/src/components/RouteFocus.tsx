import { useEffect, useRef, useState } from 'react'
import { useLocation } from 'react-router-dom'

/**
 * After a navigation: names the browser tab after the page title, moves
 * keyboard focus to that title (so Tab continues in the new page, not in the
 * menu) and tells screen readers which page opened.
 */
export default function RouteFocus({ mainId }: { mainId: string }) {
  const { pathname } = useLocation()
  // The path seen last; StrictMode runs the effect twice for the same path.
  const last = useRef<string | null>(null)
  const [said, setSaid] = useState('')

  useEffect(() => {
    const main = document.getElementById(mainId)
    if (!main) return
    const initial = last.current === null || last.current === pathname
    last.current = pathname
    let done = false
    const apply = () => {
      const h1 = main.querySelector('h1')
      if (done || !h1) return done
      done = true
      const text = (h1.textContent || '').replace(/\s+/g, ' ').trim()
      document.title = text ? `${text} · Dockpilot` : 'Dockpilot'
      // On the first load focus stays where the browser put it.
      if (!initial) {
        if (!main.contains(document.activeElement) || document.activeElement === main) {
          h1.setAttribute('tabindex', '-1')
          h1.focus({ preventScroll: true })
        }
        setSaid(text ? `Página: ${text}` : '')
      }
      return true
    }
    if (apply()) return
    // Lazy screens and data arrive after the route changes: wait for the title.
    const watch = new MutationObserver(() => {
      if (apply()) watch.disconnect()
    })
    watch.observe(main, { childList: true, subtree: true })
    const stop = window.setTimeout(() => watch.disconnect(), 8000)
    return () => {
      watch.disconnect()
      window.clearTimeout(stop)
    }
  }, [pathname, mainId])

  return (
    <div className="sr-only" aria-live="polite" aria-atomic="true">
      {said}
    </div>
  )
}
