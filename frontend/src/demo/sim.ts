// Simulated CI/CD runs for the demo build. A run moves through its steps on a
// fixed timeline from the moment it starts, so the run page, the log and the
// overview all advance on their own while someone is looking.

import type { CIRun, StepState } from '../api/pipelineTypes'

const STEP_PLAN = [
  { name: 'checkout', kind: 'checkout', start: 0, end: 2 },
  { name: 'testes', kind: 'run', start: 2, end: 9 },
  { name: 'imagem', kind: 'build', start: 9, end: 16 },
] as const
const DEPLOY_SECONDS = 6

export interface SimRun {
  base: Omit<CIRun, 'status' | 'steps' | 'finishedAt' | 'durationSeconds'>
  image: string
  startMs: number
  needsApproval: boolean
  approvedAt?: number
  approvedBy?: string
  cancelledAt?: number
  deployTarget: string
  /** Redeploys skip straight to the deploy step. */
  deployOnly?: boolean
}

const iso = (ms: number) => new Date(ms).toISOString()
const clock = (ms: number) => new Date(ms).toTimeString().slice(0, 8)

/** When the deploy step starts, in seconds from the run's start, or undefined while it waits. */
function deployStart(r: SimRun): number | undefined {
  const built = r.deployOnly ? 0 : 16
  if (!r.needsApproval) return built
  if (!r.approvedAt) return undefined
  return Math.max(built, (r.approvedAt - r.startMs) / 1000)
}

export function snapshot(r: SimRun, now = Date.now()): CIRun {
  const t = (now - r.startMs) / 1000
  const cancelT = r.cancelledAt ? (r.cancelledAt - r.startMs) / 1000 : Infinity
  const steps: StepState[] = []
  const plan = r.deployOnly ? [] : STEP_PLAN
  for (const s of plan) {
    const st: StepState = { name: s.name, kind: s.kind, status: 'pending' }
    if (t >= s.start && cancelT > s.start) {
      st.startedAt = iso(r.startMs + s.start * 1000)
      if (t >= s.end && cancelT >= s.end) {
        st.status = 'success'
        st.finishedAt = iso(r.startMs + s.end * 1000)
        if (s.kind === 'run') st.exitCode = 0
        if (s.kind === 'build') st.detail = r.image
      } else if (cancelT < Infinity) {
        st.status = 'cancelled'
        st.finishedAt = iso(r.cancelledAt!)
      } else {
        st.status = 'running'
      }
    } else if (cancelT < Infinity) {
      st.status = 'cancelled'
    }
    steps.push(st)
  }
  const ds = deployStart(r)
  const deploy: StepState = { name: r.deployTarget, kind: 'deploy', status: 'pending' }
  let status: CIRun['status'] = 'running'
  let finishedAt: string | undefined
  if (ds !== undefined && t >= ds && cancelT > ds) {
    deploy.startedAt = iso(r.startMs + ds * 1000)
    if (t >= ds + DEPLOY_SECONDS) {
      deploy.status = 'success'
      deploy.finishedAt = iso(r.startMs + (ds + DEPLOY_SECONDS) * 1000)
      deploy.detail = r.image
      status = 'success'
      finishedAt = deploy.finishedAt
    } else {
      deploy.status = 'running'
    }
  } else if (cancelT < Infinity) {
    deploy.status = 'cancelled'
  }
  steps.push(deploy)

  if (cancelT < Infinity && status !== 'success') {
    status = 'cancelled'
    finishedAt = iso(r.cancelledAt!)
  } else if (status !== 'success' && ds === undefined && t >= 16) {
    status = 'waiting_approval'
  }
  const end = finishedAt ? Date.parse(finishedAt) : now
  return {
    ...r.base,
    status,
    steps,
    approvedBy: r.approvedBy,
    cancelledBy: r.cancelledAt ? 'ana@org.dev' : undefined,
    finishedAt,
    durationSeconds: Math.round((end - r.startMs) / 1000),
    deploys:
      status === 'success'
        ? [{ type: 'compose', target: r.deployTarget, hostId: r.base.hostId, image: r.image, at: finishedAt!, healthy: true }]
        : undefined,
  }
}

export function logText(r: SimRun, now = Date.now()): string {
  const t = (now - r.startMs) / 1000
  const cancelT = r.cancelledAt ? (r.cancelledAt - r.startMs) / 1000 : Infinity
  const short = (r.base.commit || '').slice(0, 7)
  const total = r.deployOnly ? 1 : 4
  const lines: [number, string, boolean][] = [] // [at, text, system line]
  const sys = (at: number, text: string) => lines.push([at, text, true])
  const out = (at: number, text: string) => lines.push([at, text, false])

  sys(0, `Dockpilot CI/CD · ${r.base.pipelineName} · execução #${r.base.number} · gatilho ${r.base.trigger}`)
  sys(0, `commit ${short} · ${r.base.author} · ${r.base.commitMessage}`)
  if (!r.deployOnly) {
    sys(0.1, `━━ passo 1/${total} · checkout (checkout) ━━`)
    out(0.4, `git fetch --depth=50 origin ${r.base.ref}`)
    out(1.2, `HEAD agora em ${short} ${r.base.commitMessage}`)
    sys(2, 'passo checkout ok em 2s')
    sys(2.1, `━━ passo 2/${total} · testes (run) ━━`)
    out(2.4, `> ${r.base.pipelineName}@2.3.0 test`)
    out(2.5, '> vitest run')
    out(3.6, ' ✓ src/carrinho.test.ts (12 testes) 412ms')
    out(4.8, ' ✓ src/checkout.test.ts (18 testes) 902ms')
    out(6.1, ' ✓ src/pix.test.ts (9 testes) 655ms')
    out(7.2, ' ✓ src/frete.test.ts (3 testes) 120ms')
    out(8.4, ' Test Files  4 passed (4)')
    out(8.4, '      Tests  42 passed (42)')
    sys(9, 'passo testes ok em 7s')
    sys(9.1, `━━ passo 3/${total} · imagem (build) ━━`)
    out(9.4, '#1 [internal] load build definition from Dockerfile')
    out(10.2, '#5 [build 2/4] RUN npm ci')
    out(12.1, '#7 [build 4/4] RUN npm run build')
    out(13.6, '#9 exporting to image')
    out(14.4, `#9 naming to ${r.image} done`)
    sys(14.6, `push ${r.image}`)
    sys(16, 'passo imagem ok em 7s')
  }
  const ds = deployStart(r)
  if (ds === undefined) {
    if (r.needsApproval) sys(16.05, '⏸ aguardando aprovação para o deploy')
  } else {
    if (r.needsApproval) {
      sys(16.05, '⏸ aguardando aprovação para o deploy')
      sys(ds, `aprovado por ${r.approvedBy || 'ana@org.dev'}`)
    }
    sys(ds + 0.05, `━━ passo ${total}/${total} · ${r.deployTarget} (deploy) ━━`)
    out(ds + 0.6, `docker compose -p ${r.base.pipelineName} up -d --remove-orphans`)
    out(ds + 1.5, ` Container ${r.base.pipelineName}-web-1  Recreate`)
    out(ds + 2.4, ` Container ${r.base.pipelineName}-web-1  Started`)
    sys(ds + 2.6, `health check: aguardando ${r.base.pipelineName} ficar saudável`)
    sys(ds + 5, `${r.base.pipelineName} saudável (1/1)`)
    sys(ds + DEPLOY_SECONDS, `✔ deploy concluído em ${r.deployTarget}`)
    sys(ds + DEPLOY_SECONDS, `execução #${r.base.number} concluída com sucesso em ${Math.round(ds + DEPLOY_SECONDS)}s`)
  }
  if (cancelT < Infinity) sys(cancelT, '✖ execução cancelada por ana@org.dev')

  return lines
    .filter(([at]) => at <= t && at <= cancelT + 0.01)
    .map(([at, text, isSys]) => (isSys ? `[${clock(r.startMs + at * 1000)}] ▸ ${text}` : text))
    .join('\n') + '\n'
}
