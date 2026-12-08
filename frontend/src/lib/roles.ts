import { useAuth } from '../context/AuthContext'

const rank: Record<string, number> = { viewer: 1, auditor: 2, operator: 3, admin: 4 }

/** Operators and admins change things; viewers and auditors only read. The API
 * enforces the same rule: this only hides buttons that would fail. */
export function useCanOperate() {
  const { user, authEnabled } = useAuth()
  if (!authEnabled) return true
  return (rank[(user?.role || '').toLowerCase()] || 0) >= rank.operator
}

/** Admins change instance-wide settings (Organização → Entrega, people, agents). */
export function useIsAdmin() {
  const { user, authEnabled } = useAuth()
  if (!authEnabled) return true
  return (user?.role || '').toLowerCase() === 'admin'
}
