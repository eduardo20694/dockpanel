import { FormEvent, useState } from 'react'
import { useAuth } from '../context/AuthContext'
import ThemeToggle from '../components/ThemeToggle'
import { DEMO } from '../lib/demo'
import { BrandMark } from '../components/Sidebar'
import { IconCheck, IconGitBranch, IconKey, IconShield, IconSwarm } from '../components/icons'

const features = [
  { icon: IconSwarm, title: 'Docker e Swarm nativos', text: 'Containers, stacks, serviços e nós no mesmo lugar, direto na Engine API.' },
  { icon: IconGitBranch, title: 'CI/CD com rollback', text: 'Do push ao deploy com health check. Se cair, volta sozinho.' },
  { icon: IconShield, title: 'Auditoria e cofre', text: 'Tudo que muda fica na trilha. Segredos cifrados, nunca na tela.' },
  { icon: IconKey, title: 'MCP para Claude e Cursor', text: 'As mesmas operações como ferramentas, com chave por pessoa.' },
]

const steps = [
  { name: 'checkout', time: '1s' },
  { name: 'testes', time: '48s' },
  { name: 'imagem', time: '37s' },
  { name: 'deploy · produção', time: 'agora', live: true },
]

export default function Login() {
  const { login } = useAuth()
  const [email, setEmail] = useState(DEMO ? 'ana@org.dev' : '')
  const [password, setPassword] = useState(DEMO ? 'demonstracao' : '')
  const [showPass, setShowPass] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)

  async function onSubmit(e: FormEvent) {
    e.preventDefault()
    setError(null)
    setLoading(true)
    try {
      await login(email.trim(), password)
    } catch (err: any) {
      setError(err.message || 'Falha ao entrar')
    } finally {
      setLoading(false)
    }
  }

  return (
    <div className="login-shell">
      <aside className="login-hero" aria-hidden>
        <div className="flex items-center gap-3">
          <BrandMark size={38} />
          <span className="font-display font-semibold text-[17px] tracking-tight">Dockpilot</span>
        </div>

        <div className="max-w-xl">
          <div className="inline-flex items-center gap-2 mb-6 text-[11px] font-semibold uppercase tracking-[0.2em] text-[#cfc8ff]">
            <span className="inline-block w-4 h-px bg-gradient-to-r from-[#b197fc] to-[#3ab7f5]" />
            Operação de containers
          </div>
          <p className="login-headline">Do commit ao container,<br />sem perder o controle.</p>
          <p className="mt-5 text-[15px] leading-relaxed text-[#a9b0c2] max-w-md">
            Um painel para o Docker da organização inteira: diagnóstico, deploy, CI/CD e segurança, rodando no seu próprio host.
          </p>

          <div className="mt-10 grid grid-cols-2 gap-x-8 gap-y-6">
            {features.map((f) => (
              <div key={f.title} className="login-feature">
                <span className="login-feature-icon"><f.icon size={17} /></span>
                <div className="min-w-0">
                  <div className="text-[13.5px] font-semibold text-white">{f.title}</div>
                  <div className="text-[12.5px] leading-snug text-[#8f97ab] mt-1">{f.text}</div>
                </div>
              </div>
            ))}
          </div>
        </div>

        <div className="login-pipeline">
          <div className="flex items-center justify-between mb-3">
            <div className="text-[12px] font-semibold text-white">loja-web <span className="text-[#8f97ab] font-normal">#128 · main</span></div>
            <span className="pill pill-live !text-[11px]"><span className="pill-dot" />rodando</span>
          </div>
          {steps.map((s) => (
            <div key={s.name} className="login-pipeline-step">
              {s.live ? (
                <span className="glyph glyph-live w-5 h-5"><span className="glyph-spin" /></span>
              ) : (
                <span className="glyph glyph-ok w-5 h-5"><IconCheck size={12} strokeWidth={2.6} /></span>
              )}
              <span className="flex-1">{s.name}</span>
              <span className="text-[11px] text-[#6f778c] tabular-nums">{s.time}</span>
            </div>
          ))}
          <div className="login-pipeline-bar" />
        </div>
      </aside>

      <main className="login-main">
        <div className="login-orb login-orb-a" />
        <div className="login-orb login-orb-b" />
        <div className="login-topbar">
          <span className="lg:invisible flex items-center gap-2.5">
            <BrandMark size={30} />
            <span className="font-display font-semibold text-text">Dockpilot</span>
          </span>
          <ThemeToggle />
        </div>

        <div className="login-center">
          <div className="login-card">
            <div className="mb-9">
              <h1 className="login-title">Dockpilot</h1>
              <p className="text-[15px] text-text-muted mt-2">Entre para operar seus ambientes Docker.</p>
            </div>

            {DEMO && (
              <div className="alert-info mb-6 text-[13px] leading-relaxed">
                <strong className="font-semibold">Demonstração.</strong> Os dados são de exemplo e nada aqui fala com um Docker de verdade.
                É só clicar em Entrar.
              </div>
            )}
            <form onSubmit={onSubmit} className="space-y-5">
              <label className="field">
                <span className="field-label">Email</span>
                <input
                  className="input !h-11"
                  type="email"
                  autoComplete="username"
                  required
                  autoFocus
                  placeholder="voce@empresa.com"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                />
              </label>
              <label className="field">
                <span className="field-label">Senha</span>
                <span className="relative block">
                  <input
                    className="input !h-11 pr-20"
                    type={showPass ? 'text' : 'password'}
                    autoComplete="current-password"
                    required
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                  />
                  <button
                    type="button"
                    className="absolute right-1.5 top-1/2 -translate-y-1/2 btn-ghost btn-sm"
                    onClick={() => setShowPass((v) => !v)}
                  >
                    {showPass ? 'Ocultar' : 'Mostrar'}
                  </button>
                </span>
              </label>
              {error && <div role="alert" className="alert-danger">{error}</div>}
              <button type="submit" className="login-submit" disabled={loading}>
                {loading ? 'Entrando…' : 'Entrar'}
              </button>
            </form>

            <p className="mt-10 text-xs text-text-faint leading-relaxed">
              Acesso restrito. Cada ação fica registrada na trilha de auditoria da organização.
            </p>
          </div>
        </div>
      </main>
    </div>
  )
}
