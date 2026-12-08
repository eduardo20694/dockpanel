import { lazy, Suspense } from 'react'
import { Routes, Route, Navigate, Outlet, useParams } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { AuthProvider, useAuth } from './context/AuthContext'
import { HostProvider } from './context/HostContext'
import { ThemeProvider } from './context/ThemeContext'
import { NavProvider } from './context/NavContext'
import Sidebar from './components/Sidebar'
import TopBar from './components/TopBar'
import ErrorBoundary from './components/ErrorBoundary'
import { LoadingState } from './components/BackendState'
import Login from './pages/Login'
import Dashboard from './pages/Dashboard'
import { CommandPaletteProvider } from './components/CommandPalette'
import { DeliveryProvider } from './context/DeliveryContext'
import DeliveryGate from './components/DeliveryGate'
import RouteFocus from './components/RouteFocus'

// Each screen is its own chunk, so the first load only carries the shell,
// the login and the dashboard.
const Problems = lazy(() => import('./pages/Problems'))
const Containers = lazy(() => import('./pages/Containers'))
const Images = lazy(() => import('./pages/Images'))
const Volumes = lazy(() => import('./pages/Volumes'))
const Networks = lazy(() => import('./pages/Networks'))
const Deploy = lazy(() => import('./pages/Deploy'))
const Stacks = lazy(() => import('./pages/Stacks'))
const Security = lazy(() => import('./pages/Security'))
const Investigate = lazy(() => import('./pages/Investigate'))
const Cleanup = lazy(() => import('./pages/Cleanup'))
const Alerts = lazy(() => import('./pages/Alerts'))
const Metrics = lazy(() => import('./pages/Metrics'))
const LogCenter = lazy(() => import('./pages/LogCenter'))
const Broke = lazy(() => import('./pages/Broke'))
const Settings = lazy(() => import('./pages/Settings'))
const APIKeys = lazy(() => import('./pages/APIKeys'))
const GitOps = lazy(() => import('./pages/GitOps'))
const Secrets = lazy(() => import('./pages/Secrets'))
const Updates = lazy(() => import('./pages/Updates'))
const Access = lazy(() => import('./pages/Access'))
const Templates = lazy(() => import('./pages/Templates'))
const Report = lazy(() => import('./pages/Report'))
const Swarm = lazy(() => import('./pages/Swarm'))
const SwarmStack = lazy(() => import('./pages/SwarmStack'))
const Kubernetes = lazy(() => import('./pages/Kubernetes'))
const Identity = lazy(() => import('./pages/Identity'))
const Agents = lazy(() => import('./pages/Agents'))
const Observe = lazy(() => import('./pages/Observe'))
const Notify = lazy(() => import('./pages/Notify'))
const Editor = lazy(() => import('./pages/Editor'))
const Files = lazy(() => import('./pages/Files'))
const CICD = lazy(() => import('./pages/CICD'))
const CIMetricsPage = lazy(() => import('./pages/CIMetrics'))
const CIRunPage = lazy(() => import('./pages/CIRun'))
const PipelineEditor = lazy(() => import('./pages/PipelineEditor'))
const GitRepos = lazy(() => import('./pages/GitRepos'))
const Apps = lazy(() => import('./pages/Apps'))
const AppNew = lazy(() => import('./pages/AppNew'))
const AppDetail = lazy(() => import('./pages/AppDetail'))
const Deploys = lazy(() => import('./pages/Deploys'))
const RunPage = lazy(() => import('./pages/Deploys').then((m) => ({ default: m.RunPage })))

const queryClient = new QueryClient({
  defaultOptions: { queries: { staleTime: 15_000, retry: 1 } },
})

// One editor per stack: opening another stack starts from a clean state.
function SwarmStackByName() {
  const { name } = useParams()
  return <SwarmStack key={name} />
}

function skipToContent(e: React.MouseEvent<HTMLAnchorElement>) {
  e.preventDefault()
  document.getElementById('conteudo')?.focus()
}

function PanelShell() {
  return (
    <HostProvider>
      <DeliveryProvider>
        <NavProvider>
          <CommandPaletteProvider>
            <a href="#conteudo" className="skip-link" onClick={skipToContent}>
              Pular para o conteúdo
            </a>
            <div className="app-shell">
              <div className="aurora" aria-hidden />
              <Sidebar />
              <div className="flex-1 flex flex-col min-w-0 overflow-hidden">
                <TopBar />
                <main id="conteudo" tabIndex={-1} className="flex-1 overflow-y-auto">
                  <div className="app-bg">
                    <Suspense fallback={<LoadingState />}>
                      <Outlet />
                    </Suspense>
                  </div>
                </main>
              </div>
            </div>
            <RouteFocus mainId="conteudo" />
          </CommandPaletteProvider>
        </NavProvider>
      </DeliveryProvider>
    </HostProvider>
  )
}

function AppRoutes() {
  const { user, authEnabled, loading } = useAuth()

  if (loading) {
    return (
      <div className="h-screen flex items-center justify-center bg-base">
        <div className="aurora" aria-hidden />
        <LoadingState label="Carregando sessão…" />
      </div>
    )
  }

  if (authEnabled && !user) {
    return (
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route path="*" element={<Navigate to="/login" replace />} />
      </Routes>
    )
  }

  return (
    <Routes>
      <Route path="/login" element={<Navigate to="/" replace />} />
      <Route element={<PanelShell />}>
        <Route path="/" element={<Dashboard />} />
        <Route path="/apps" element={<DeliveryGate side="apps"><Apps /></DeliveryGate>} />
        <Route path="/apps/new" element={<DeliveryGate side="apps"><AppNew /></DeliveryGate>} />
        <Route path="/apps/:id" element={<DeliveryGate side="apps"><AppDetail /></DeliveryGate>} />
        <Route path="/deploys" element={<DeliveryGate side="apps"><Deploys /></DeliveryGate>} />
        <Route path="/runs/:id" element={<DeliveryGate side="apps"><RunPage /></DeliveryGate>} />
        <Route path="/broke" element={<Broke />} />
        <Route path="/problems" element={<Problems />} />
        <Route path="/settings" element={<Settings />} />
        <Route path="/chaves" element={<APIKeys />} />
        <Route path="/gitops" element={<GitOps />} />
        <Route path="/cicd" element={<DeliveryGate side="pipelines"><CICD /></DeliveryGate>} />
        <Route path="/cicd/metrics" element={<DeliveryGate side="pipelines"><CIMetricsPage /></DeliveryGate>} />
        <Route path="/cicd/runs/:id" element={<DeliveryGate side="pipelines"><CIRunPage /></DeliveryGate>} />
        <Route path="/cicd/pipelines/:id" element={<DeliveryGate side="pipelines"><PipelineEditor /></DeliveryGate>} />
        <Route path="/git" element={<DeliveryGate side="pipelines"><GitRepos /></DeliveryGate>} />
        <Route path="/segredos" element={<Secrets />} />
        <Route path="/atualizacoes" element={<Updates />} />
        <Route path="/acesso" element={<Access />} />
        <Route path="/templates" element={<Templates />} />
        <Route path="/relatorio" element={<Report />} />
        <Route path="/identidade" element={<Identity />} />
        <Route path="/agentes" element={<Agents />} />
        <Route path="/observabilidade" element={<Observe />} />
        <Route path="/notificacoes" element={<Notify />} />
        <Route path="/editor" element={<Editor />} />
        <Route path="/arquivos" element={<Files />} />
        <Route path="/stacks" element={<Stacks />} />
        <Route path="/swarm" element={<Swarm />} />
        <Route path="/swarm/nova-stack" element={<SwarmStack key="nova" />} />
        <Route path="/swarm/stacks/:name" element={<SwarmStackByName />} />
        <Route path="/kubernetes" element={<Kubernetes />} />
        <Route path="/security" element={<Security />} />
        <Route path="/alerts" element={<Alerts />} />
        <Route path="/containers" element={<Containers />} />
        <Route path="/investigate/:id" element={<Investigate />} />
        <Route path="/images" element={<Images />} />
        <Route path="/volumes" element={<Volumes />} />
        <Route path="/networks" element={<Networks />} />
        <Route path="/cleanup" element={<Cleanup />} />
        <Route path="/deploy" element={<Deploy />} />
        <Route path="/metrics" element={<Metrics />} />
        <Route path="/logs" element={<LogCenter />} />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  )
}

export default function App() {
  return (
    <ErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <AuthProvider>
            <AppRoutes />
          </AuthProvider>
        </ThemeProvider>
      </QueryClientProvider>
    </ErrorBoundary>
  )
}
