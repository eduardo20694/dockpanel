export type AgentState = 'self' | 'online' | 'offline' | 'starting' | 'missing'

export interface ClusterNode {
  id: string
  hostname: string
  role: 'manager' | 'worker' | string
  leader: boolean
  reachability?: string
  state: string
  availability: string
  addr?: string
  engine?: string
  os?: string
  arch?: string
  cpus?: number
  memoryBytes?: number
  labels?: Record<string, string>
  tasks: number
  agent: AgentState
  agentAddr?: string
  agentError?: string
  hostId?: string
}

export interface SwarmCluster {
  enabled: boolean
  manager: boolean
  managerHost?: string
  cluster?: string
  service: string
  serviceFound: boolean
  keyed: boolean
  nodes: ClusterNode[]
  lastScan?: string
  error?: string
}

export interface SwarmStackRevision {
  id: string
  project: string
  at: string
  actor?: string
  action?: string
  tag?: string
  /** Empty for viewers; tokens masked for operators. */
  compose: string
}

export interface SwarmStackCurrent {
  stack: string
  compose: string
  /** dockpilot: the last deploy made here · generated: written from the running services */
  source: 'dockpilot' | 'generated'
  revision?: SwarmStackRevision
  /** The services running changed since the last deploy from here. */
  drift?: boolean
  /** What runs now, written as compose (with drift). */
  generated?: string
  notes?: string[]
  services: string[]
}

export interface SwarmStackResult {
  output: string
  revision: SwarmStackRevision
}

export interface PlacementProblem {
  service: string
  constraints: string[]
  reason: string
}
