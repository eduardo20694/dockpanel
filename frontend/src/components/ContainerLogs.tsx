import { createPortal } from 'react-dom'
import { useEffect, useRef, useState } from 'react'
import { api } from '../api/client'
import { useHost } from '../context/HostContext'
import { useDialogFocus } from '../lib/useDialogFocus'

function hostHeaders(hostId: string): Record<string, string> {
  return hostId && hostId !== 'default' ? { 'X-Dockpanel-Host': hostId } : {}
}

export default function ContainerLogs({ containerId, containerName, onClose }: { containerId: string; containerName: string; onClose: () => void }) {
  const [lines, setLines] = useState<string[]>([])
  const boxRef = useRef<HTMLDivElement>(null)
  const { hostId } = useHost()

  useEffect(() => {
    const controller = new AbortController()
    setLines([])
    fetch(api.containers.logsUrl(containerId), { signal: controller.signal, headers: hostHeaders(hostId) }).then(async (res) => {
      if (!res.ok) { setLines([`HTTP ${res.status}`]); return }
      const reader = res.body?.getReader()
      const decoder = new TextDecoder()
      if (!reader) return
      while (true) {
        const { done, value } = await reader.read()
        if (done) break
        const clean = decoder.decode(value).replace(/[\x00-\x08\x0e-\x1f]/g, '')
        setLines((prev) => [...prev, ...clean.split('\n').filter(Boolean)].slice(-500))
      }
    })
    return () => controller.abort()
  }, [containerId, hostId])

  useEffect(() => { boxRef.current?.scrollTo({ top: boxRef.current.scrollHeight }) }, [lines])
  const windowRef = useRef<HTMLDivElement>(null)
  useDialogFocus(windowRef, onClose)

  return createPortal(
    <div className="console-root" role="dialog" aria-modal="true" aria-label={`Logs de ${containerName}`}>
      <div ref={windowRef} className="console-window max-w-4xl h-[78vh]">
        <div className="console-head">
          <span className="console-lights" aria-hidden><i /><i /><i /></span>
          <span className="font-mono text-[13px] text-text-muted truncate">
            logs · <span className="text-text font-medium">{containerName}</span>
          </span>
          <span className="live-dot w-1.5 h-1.5" aria-hidden />
          <span className="text-xs text-text-faint">ao vivo</span>
          <button type="button" onClick={onClose} className="btn-ghost btn-sm ml-auto">Fechar</button>
        </div>
        <div ref={boxRef} className="console-body flex-1 overflow-y-auto p-4 font-mono text-xs leading-relaxed">
          {lines.length === 0 && <span className="console-faint">Aguardando stream…</span>}
          {lines.map((l, i) => <div key={i} className="console-line">{l}</div>)}
        </div>
      </div>
    </div>,
    document.body,
  )
}
