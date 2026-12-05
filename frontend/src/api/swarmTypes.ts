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
