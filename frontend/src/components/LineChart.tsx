import { useEffect, useMemo, useRef, useState } from 'react'

export interface Series {
  key: string
  name: string
  color: string
}

interface Props {
  data: Record<string, number | string>[]
  series: Series[]
  /** Field with the x label of each point. */
  xKey: string
  yMax?: number
  unit?: string
  height?: number
}

const PAD = { top: 30, right: 12, bottom: 28, left: 40 }

/** A small SVG line chart: gradient areas, grid, x labels and a hover readout. */
export default function LineChart({ data, series, xKey, yMax = 100, unit = '', height = 320 }: Props) {
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)
  const [hover, setHover] = useState<number | null>(null)

  useEffect(() => {
    const el = box.current
    if (!el) return
    const ro = new ResizeObserver(([entry]) => setWidth(entry.contentRect.width))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const w = Math.max(0, width - PAD.left - PAD.right)
  const h = height - PAD.top - PAD.bottom
  const x = (i: number) => PAD.left + (data.length < 2 ? w / 2 : (i / (data.length - 1)) * w)
  const y = (v: number) => PAD.top + h - (Math.min(Math.max(v, 0), yMax) / yMax) * h

  const paths = useMemo(
    () =>
      series.map((s) => {
        const pts = data.map((d, i) => [x(i), y(Number(d[s.key]) || 0)] as const)
        const line = pts.map(([px, py], i) => `${i ? 'L' : 'M'}${px.toFixed(1)},${py.toFixed(1)}`).join('')
        const area = pts.length ? `${line}L${pts[pts.length - 1][0].toFixed(1)},${PAD.top + h}L${pts[0][0].toFixed(1)},${PAD.top + h}Z` : ''
        return { ...s, line, area }
      }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [data, series, width, height, yMax],
  )

  const ticksY = [0, 0.25, 0.5, 0.75, 1].map((f) => f * yMax)
  const labelEvery = Math.max(1, Math.ceil(data.length / Math.max(2, Math.floor(w / 110))))

  function onMove(e: React.PointerEvent<SVGSVGElement>) {
    if (data.length === 0) return
    const rect = e.currentTarget.getBoundingClientRect()
    const rel = (e.clientX - rect.left - PAD.left) / Math.max(1, w)
    setHover(Math.round(Math.min(1, Math.max(0, rel)) * (data.length - 1)))
  }

  // The hover readout needs a mouse; screen readers get the gist in words.
  const summary = series
    .map((s) => {
      const vals = data.map((d) => Number(d[s.key])).filter((v) => Number.isFinite(v))
      if (!vals.length) return `${s.name}: sem dados`
      const r = (n: number) => (Math.round(n * 10) / 10).toLocaleString('pt-BR')
      return `${s.name}: agora ${r(vals[vals.length - 1])}${unit}, pico ${r(Math.max(...vals))}${unit}`
    })
    .join('; ')
  const hv = hover !== null ? data[hover] : null
  const tipLeft = hover !== null ? x(hover) : 0

  return (
    <div ref={box} className="relative w-full select-none" style={{ height }}>
      {width > 0 && (
        <svg width={width} height={height} onPointerMove={onMove} onPointerLeave={() => setHover(null)} role="img" aria-label={summary}>
          <defs>
            {series.map((s) => (
              <linearGradient key={s.key} id={`lc-${s.key}`} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={s.color} stopOpacity="0.28" />
                <stop offset="100%" stopColor={s.color} stopOpacity="0" />
              </linearGradient>
            ))}
          </defs>
          {ticksY.map((t) => (
            <g key={t}>
              <line x1={PAD.left} x2={PAD.left + w} y1={y(t)} y2={y(t)} stroke="var(--c-border)" strokeDasharray={t === 0 ? undefined : '3 4'} />
              <text x={PAD.left - 8} y={y(t) + 3.5} textAnchor="end" fontSize="10" fill="var(--c-text-faint)">
                {Math.round(t)}
                {unit}
              </text>
            </g>
          ))}
          {data.map((d, i) =>
            i % labelEvery === 0 ? (
              <text key={i} x={x(i)} y={height - 8} textAnchor="middle" fontSize="10" fill="var(--c-text-faint)">
                {String(d[xKey])}
              </text>
            ) : null,
          )}
          {paths.map((p) => (
            <g key={p.key}>
              <path d={p.area} fill={`url(#lc-${p.key})`} />
              <path d={p.line} fill="none" stroke={p.color} strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" />
            </g>
          ))}
          {hover !== null && (
            <g>
              <line x1={tipLeft} x2={tipLeft} y1={PAD.top} y2={PAD.top + h} stroke="var(--c-border-strong)" />
              {series.map((s) => (
                <circle key={s.key} cx={tipLeft} cy={y(Number(data[hover][s.key]) || 0)} r="4" fill={s.color} stroke="var(--c-base)" strokeWidth="2" />
              ))}
            </g>
          )}
        </svg>
      )}
      {hv && (
        <div
          className="pointer-events-none absolute top-2 z-10 rounded-xl px-3 py-2 text-xs shadow-elevated"
          style={{
            left: Math.min(Math.max(tipLeft - 80, 0), Math.max(0, width - 170)),
            background: 'var(--c-elevated)',
            border: '1px solid var(--c-border)',
          }}
        >
          <div className="text-text-faint mb-1">{String(hv[xKey])}</div>
          {series.map((s) => (
            <div key={s.key} className="flex items-center gap-2 tabular-nums">
              <span className="w-2 h-2 rounded-full" style={{ background: s.color }} />
              <span className="text-text-muted">{s.name}</span>
              <span className="ml-auto font-semibold text-text">
                {Number(hv[s.key]).toFixed(1)}
                {unit}
              </span>
            </div>
          ))}
        </div>
      )}
      <div className="absolute right-2 top-0 flex items-center gap-4 text-xs text-text-muted">
        {series.map((s) => (
          <span key={s.key} className="flex items-center gap-1.5">
            <span className="w-2.5 h-[3px] rounded-full" style={{ background: s.color }} />
            {s.name}
          </span>
        ))}
      </div>
    </div>
  )
}
