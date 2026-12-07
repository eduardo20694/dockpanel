import { useHost, type DockerHost } from '../context/HostContext'

const kindLabel: Record<string, string> = {
  docker: 'Docker',
  podman: 'Podman',
  swarm: 'Swarm',
  kubernetes: 'Kubernetes',
  k8s: 'Kubernetes',
  auto: 'detectando',
}

const statusLabel: Record<string, string> = {
  online: 'online',
  offline: 'offline',
  attention: 'atenção',
}

function optionLabel(h: DockerHost) {
  const kind = kindLabel[h.kind || h.detectedKind || 'docker'] || h.kind
  const role = h.role === 'manager' ? ' manager' : h.role === 'worker' ? ' worker' : ''
  const status = statusLabel[h.status || 'online'] || h.status
  return `${h.label} · ${kind}${role} · ${status}`
}

/** Ambiente atual: ponto de status, tipo detectado e papel no Swarm. */
export default function HostSwitcher() {
  const { hosts, hostId, setHostId, loading, hostDetail } = useHost()
  if (loading) return null
  if (hosts.length === 0) {
    return (
      <span className="pill pill-warn" title="Nenhum ambiente respondeu">
        <span className="pill-dot" />
        Nenhum ambiente
      </span>
    )
  }
  const current = hosts.find((h) => h.id === hostId)
  const status = current?.status || 'online'
  const detail = current?.detail || hostDetail
  return (
    <div className="host-pill" data-testid="ambiente" title={detail}>
      <span className={`status-dot status-dot-${status === 'offline' ? 'offline' : status === 'attention' ? 'attention' : 'online'}`} />
      <select
        className="max-w-[170px] sm:max-w-[260px] truncate"
        value={hostId}
        onChange={(e) => setHostId(e.target.value)}
        aria-label="Ambiente"
      >
        {hosts.map((h) => (
          <option key={h.id} value={h.id} title={h.detail || ''}>
            {optionLabel(h)}
          </option>
        ))}
      </select>
    </div>
  )
}
