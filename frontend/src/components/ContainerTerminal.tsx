import { createPortal } from 'react-dom'
import { useEffect, useRef } from 'react'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'

export default function ContainerTerminal({
  containerId,
  containerName,
  wsUrl,
  onClose,
}: {
  containerId: string
  containerName: string
  wsUrl: string
  onClose: () => void
}) {
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!ref.current) return
    const bg = getComputedStyle(document.documentElement).getPropertyValue('--c-terminal-bg').trim() || '#030305'
    const term = new Terminal({
      theme: {
        background: bg,
        foreground: '#e6e8f0',
        cursor: '#a597ff',
        selectionBackground: 'rgba(139, 123, 255, 0.3)',
      },
      fontFamily: '"Geist Mono", ui-monospace, Menlo, monospace',
      fontSize: 13,
      cursorBlink: true,
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(ref.current)
    fit.fit()

    const ws = new WebSocket(wsUrl)
    ws.binaryType = 'arraybuffer'
    ws.onmessage = (ev) => {
      if (typeof ev.data === 'string') term.write(ev.data)
      else term.write(new Uint8Array(ev.data as ArrayBuffer))
    }
    ws.onclose = () => term.writeln('\r\n[sessão encerrada]')
    term.onData((data) => { if (ws.readyState === WebSocket.OPEN) ws.send(data) })
    term.onResize(({ cols, rows }) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'resize', cols, rows }))
    })

    const onResize = () => fit.fit()
    window.addEventListener('resize', onResize)
    return () => { window.removeEventListener('resize', onResize); ws.close(); term.dispose() }
  }, [containerId, wsUrl])

  return createPortal(
    <div className="console-root" role="dialog" aria-modal="true" aria-label={`Terminal de ${containerName}`}>
      <div className="console-window max-w-5xl max-h-[88vh]">
        <div className="console-head">
          <span className="console-lights" aria-hidden><i /><i /><i /></span>
          <span className="font-mono text-[13px] text-text-muted truncate">
            terminal · <span className="text-text font-medium">{containerName}</span>
          </span>
          <span className="hidden sm:inline text-xs text-text-faint">comandos entram na auditoria</span>
          <button type="button" onClick={onClose} className="btn-ghost btn-sm ml-auto">Fechar</button>
        </div>
        <div ref={ref} className="console-body flex-1 p-3 min-h-[440px]" />
      </div>
    </div>,
    document.body,
  )
}
