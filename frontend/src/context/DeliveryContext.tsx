import { createContext, useCallback, useContext, useEffect, useMemo, useState, ReactNode } from 'react'
import { api, type DeliveryMode, type DeliveryState } from '../api/client'

interface DeliveryContextValue {
  mode: DeliveryMode
  /** The Apps CI/CD is on (repo → app with domain and HTTPS). */
  apps: boolean
  /** The Pipelines CI/CD is on (YAML steps, compose, stack or service). */
  pipelines: boolean
  state: DeliveryState | null
  loading: boolean
  /** Saves a new mode (admins) and updates every screen. */
  setMode: (mode: DeliveryMode) => Promise<DeliveryState>
  refresh: () => void
}

const both = (mode: DeliveryMode, side: 'apps' | 'pipelines') => mode === 'both' || mode === side

const DeliveryContext = createContext<DeliveryContextValue>({
  mode: 'both',
  apps: true,
  pipelines: true,
  state: null,
  loading: false,
  setMode: () => Promise.reject(new Error('sem provedor')),
  refresh: () => {},
})

export function DeliveryProvider({ children }: { children: ReactNode }) {
  const [state, setState] = useState<DeliveryState | null>(null)
  const [loading, setLoading] = useState(true)
  const [version, setVersion] = useState(0)

  useEffect(() => {
    let live = true
    api.delivery
      .get()
      .then((s) => live && setState(s))
      // An older backend without the setting offers both: show everything.
      .catch(() => live && setState(null))
      .finally(() => live && setLoading(false))
    return () => {
      live = false
    }
  }, [version])

  const setMode = useCallback(async (mode: DeliveryMode) => {
    const next = await api.delivery.set(mode)
    setState(next)
    return next
  }, [])

  const value = useMemo<DeliveryContextValue>(() => {
    const valid = state && ['apps', 'pipelines', 'both'].includes(state.mode)
    const mode: DeliveryMode = valid ? state.mode : 'both'
    return {
      mode,
      apps: both(mode, 'apps'),
      pipelines: both(mode, 'pipelines'),
      state,
      loading,
      setMode,
      refresh: () => setVersion((v) => v + 1),
    }
  }, [state, loading, setMode])

  return <DeliveryContext.Provider value={value}>{children}</DeliveryContext.Provider>
}

export function useDelivery() {
  return useContext(DeliveryContext)
}
