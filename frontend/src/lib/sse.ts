// Server-Sent Events over fetch: it carries the session cookie and the
// host headers like every other request, and works with the demo's fetch.

export class StreamUnavailable extends Error {}

/**
 * Reads an event stream until it ends or `signal` aborts. Throws
 * StreamUnavailable when the server does not stream (old backend, proxy),
 * so the caller can fall back to polling.
 */
export async function streamSSE(path: string, onEvent: (event: string, data: string) => void, signal: AbortSignal): Promise<void> {
  const res = await fetch(`/api${path}`, { credentials: 'include', headers: { Accept: 'text/event-stream' }, signal })
  const type = res.headers.get('content-type') || ''
  if (!res.ok || !res.body || !type.includes('text/event-stream')) {
    throw new StreamUnavailable(`stream indisponível (${res.status})`)
  }
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
  let buf = ''
  try {
    for (;;) {
      const { value, done } = await reader.read()
      if (done) return
      buf += value.replace(/\r\n/g, '\n')
      let i: number
      while ((i = buf.indexOf('\n\n')) >= 0) {
        const frame = buf.slice(0, i)
        buf = buf.slice(i + 2)
        let event = 'message'
        const data: string[] = []
        for (const line of frame.split('\n')) {
          if (line.startsWith(':')) continue
          if (line.startsWith('event:')) event = line.slice(6).trim()
          else if (line.startsWith('data:')) data.push(line.slice(5).replace(/^ /, ''))
        }
        if (data.length) onEvent(event, data.join('\n'))
      }
    }
  } finally {
    reader.releaseLock()
  }
}
