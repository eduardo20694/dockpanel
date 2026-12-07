import { useEffect, useRef, useState } from 'react'
import { api } from '../api/client'
import type { CIRun } from '../api/pipelineTypes'
import { isActive } from './pipelines'
import { StreamUnavailable, streamSSE } from './sse'

const MAX_LOG = 2_000_000

/**
 * A run and its log, live. Uses the server's event stream; when it is not
 * available (an older backend, a proxy that buffers) it polls instead.
 */
export function useRunFeed(id: string) {
  const [run, setRun] = useState<CIRun | null>(null)
  const [log, setLog] = useState('')
  const [logDone, setLogDone] = useState(false)
  const [error, setError] = useState('')
  const [mode, setMode] = useState<'stream' | 'poll' | ''>('')
  const offset = useRef(0)

  useEffect(() => {
    let stop = false
    const ctl = new AbortController()
    const timers: ReturnType<typeof setTimeout>[] = []
    const later = (fn: () => void, ms: number) => timers.push(setTimeout(fn, ms))
    setRun(null)
    setLog('')
    setLogDone(false)
    setError('')
    setMode('')
    offset.current = 0

    const appendLog = (text: string, from: number, next: number) => {
      if (from === 0 && offset.current > 0) {
        setLog(text.slice(-MAX_LOG))
      } else if (from === offset.current) {
        setLog((prev) => (prev + text).slice(-MAX_LOG))
      } else {
        return
      }
      offset.current = next
    }

    // ── polling (fallback) ──
    function poll() {
      setMode('poll')
      let finished = false
      const tick = async () => {
        try {
          const r = await api.cicd.runById(id)
          if (stop) return
          setRun(r)
          setError('')
          finished = !isActive(r)
          if (!finished) later(tick, 2000)
        } catch (e: any) {
          if (!stop) setError(e.message)
        }
      }
      const tail = async () => {
        try {
          const c = await api.cicd.log(id, offset.current)
          if (stop) return
          if (c.text) appendLog(c.text, c.offset, c.next)
          else offset.current = c.next
          if (c.next < c.size) return later(tail, 50)
          if (c.done) return setLogDone(true)
        } catch {
          // the run panel shows errors
        }
        if (!stop) later(tail, 1200)
      }
      tick()
      tail()
    }

    // ── stream ──
    let failures = 0
    async function live() {
      let done = false
      try {
        await streamSSE(
          `/cicd/runs/${encodeURIComponent(id)}/events?offset=${offset.current}`,
          (event, data) => {
            if (stop) return
            const v = JSON.parse(data)
            if (event === 'run') {
              setRun(v as CIRun)
              setError('')
              setMode('stream')
              failures = 0
            } else if (event === 'log') {
              appendLog(v.text, v.offset, v.next)
            } else if (event === 'done') {
              done = true
              setLogDone(true)
            } else if (event === 'error') {
              setError(v.error)
            }
          },
          ctl.signal,
        )
        if (stop || done) return
        // The stream closed early (restart, proxy timeout): reconnect.
        later(live, 1500)
      } catch (e) {
        if (stop) return
        failures++
        if (e instanceof StreamUnavailable || failures >= 3) {
          poll()
        } else {
          later(live, 1500 * failures)
        }
      }
    }
    live()

    return () => {
      stop = true
      ctl.abort()
      timers.forEach(clearTimeout)
    }
  }, [id])

  return { run, setRun, log, logDone, error, mode }
}
