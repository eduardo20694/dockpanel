import { useEffect, useRef, useState } from 'react'
import { StreamUnavailable, streamSSE } from './sse'

/**
 * Listens to an event stream while mounted, reconnecting when it drops.
 * After repeated failures (or when the server has no stream) it calls
 * `fallback` every `pollMs` instead. Returns whether the stream is live.
 */
export function useLiveStream(path: string, onEvent: (event: string, data: string) => void, fallback: () => void, pollMs = 4000) {
  const handler = useRef(onEvent)
  const poll = useRef(fallback)
  handler.current = onEvent
  poll.current = fallback
  const [live, setLive] = useState(false)

  useEffect(() => {
    let stop = false
    let failures = 0
    let timer: ReturnType<typeof setTimeout> | undefined
    let interval: ReturnType<typeof setInterval> | undefined
    const ctl = new AbortController()
    const startPolling = () => {
      setLive(false)
      poll.current()
      interval = setInterval(() => poll.current(), pollMs)
    }
    const connect = async () => {
      try {
        await streamSSE(
          path,
          (ev, data) => {
            if (stop) return
            failures = 0
            setLive(true)
            handler.current(ev, data)
          },
          ctl.signal,
        )
        if (!stop) timer = setTimeout(connect, 1500)
      } catch (e) {
        if (stop) return
        setLive(false)
        failures++
        if (e instanceof StreamUnavailable || failures >= 3) startPolling()
        else timer = setTimeout(connect, 1500 * failures)
      }
    }
    connect()
    return () => {
      stop = true
      ctl.abort()
      clearTimeout(timer)
      clearInterval(interval)
    }
  }, [path, pollMs])

  return live
}
