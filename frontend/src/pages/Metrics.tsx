import { useEffect, useState } from 'react'
import {
  ResponsiveContainer,
  LineChart,
  Line,
  XAxis,
  YAxis,
  Tooltip,
  CartesianGrid,
  Legend,
} from 'recharts'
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
            <Card className="p-4 h-[360px]">
              {data.length === 0 ? (
                <p className="text-sm text-text-muted p-4">Sem amostras ainda — o coletor grava a cada 30s.</p>
              ) : (
                <ResponsiveContainer width="100%" height="100%">
                  <LineChart data={data}>
                    <CartesianGrid strokeDasharray="3 3" stroke="var(--c-border)" vertical={false} />
                    <XAxis dataKey="t" tick={{ fontSize: 10 }} stroke="var(--c-text-faint)" tickLine={false} />
                    <YAxis tick={{ fontSize: 10 }} stroke="var(--c-text-faint)" unit="%" tickLine={false} axisLine={false} />
                    <Tooltip
                      contentStyle={{
                        background: 'var(--c-elevated)',
                        border: '1px solid var(--c-border)',
                        borderRadius: 12,
                        fontSize: 12,
                        color: 'var(--c-text)',
                      }}
                    />
                    <Legend wrapperStyle={{ fontSize: 12 }} />
                    <Line type="monotone" dataKey="cpu" name="CPU %" stroke="var(--c-sparkline-default)" dot={false} strokeWidth={2} />
                    <Line type="monotone" dataKey="mem" name="RAM %" stroke="#38bdf8" dot={false} strokeWidth={2} />
                  </LineChart>
                </ResponsiveContainer>
              )}
            </Card>
          </Section>
        )}
      </PageInner>
    </PageShell>
  )
}
