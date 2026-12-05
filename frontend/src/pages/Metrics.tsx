import { useEffect, useState } from 'react'
import LineChart from '../components/LineChart'
import { api } from '../api/client'
import { useHost } from '../context/HostContext'
import { LoadingState } from '../components/BackendState'
import { PageShell, PageInner, PageHeader, Card, Section } from '../components/ui'

const windows = [
  { h: 6, label: '6h' },
  { h: 24, label: '24h' },
  { h: 72, label: '3 dias' },
  { h: 168, label: '7 dias' },
  { h: 720, label: '30 dias' },
]

export default function Metrics() {
  const { hostId, hostLabel } = useHost()
  const [hours, setHours] = useState(24)
  const [data, setData] = useState<{ t: string; cpu: number; mem: number }[]>([])
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    setLoading(true)
    api.metrics
      .host(hours)
      .then((pts) =>
        setData(
          (pts || []).map((p) => ({
            t: new Date(p.t).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }),
            cpu: Math.round(p.cpu * 10) / 10,
            mem: Math.round(p.mem * 10) / 10,
          })),
        ),
      )
      .catch(() => setData([]))
      .finally(() => setLoading(false))
  }, [hostId, hours])

  return (
    <PageShell>
      <PageInner>
        <PageHeader
          eyebrow="Visão geral"
          title="Métricas"
          description={`CPU e memória do host ao longo do tempo. Histórico local (JSONL) · ${hostLabel}`}
          action={
            <div className="tabs" role="group" aria-label="Janela">
              {windows.map((w) => (
                <button
                  key={w.h}
                  type="button"
                  className="tab"
                  aria-pressed={hours === w.h}
                  onClick={() => setHours(w.h)}
                >
                  {w.label}
                </button>
              ))}
            </div>
          }
        />

        {loading ? (
          <LoadingState label="Carregando séries…" />
        ) : (
          <Section title="CPU / RAM agregados">
            <Card className="p-4 sm:p-5">
              {data.length === 0 ? (
                <p className="text-sm text-text-muted p-4">Sem amostras ainda — o coletor grava a cada 30s.</p>
              ) : (
                <LineChart
                  data={data}
                  xKey="t"
                  unit="%"
                  series={[
                    { key: 'cpu', name: 'CPU', color: 'var(--c-sparkline-default)' },
                    { key: 'mem', name: 'RAM', color: '#38bdf8' },
                  ]}
                />
              )}
            </Card>
          </Section>
        )}
      </PageInner>
    </PageShell>
  )
}
