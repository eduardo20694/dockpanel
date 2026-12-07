import { useEffect, useState } from 'react'
import { api } from '../api/client'
import { PageShell, PageInner, PageHeader, Card, Section } from '../components/ui'

export default function Identity() {
  const [providers, setProviders] = useState<{ id: string; name: string }[]>([])
  const [ldapConfigured, setLdapConfigured] = useState(false)
  const [sso, setSso] = useState(false)
  const [mfa, setMfa] = useState<string[]>([])
  const [error, setError] = useState('')

  useEffect(() => {
    api.identity.status().then((r) => {
      setProviders(r.providers || [])
      setLdapConfigured(!!r.ldapConfigured)
      setSso(!!r.sso?.enabled)
      setMfa(r.mfa || [])
    }).catch((e: Error) => setError(e.message))
  }, [])

  return (
    <PageShell>
      <PageInner>
        <PageHeader large title="Identidade" description="OIDC para Google, Microsoft Entra, Keycloak ou um issuer genérico. O login local aceita TOTP como segundo fator." />
        {error && <p className="text-sm text-tone-danger mb-4">{error}</p>}
        <Section title="Provedores">
          <div className="grid sm:grid-cols-2 gap-4">
            {providers.map((p) => (
              <Card key={p.id} className="p-5">
                <div className="font-bold">{p.name}</div>
                <p className="text-sm text-text-secondary mt-2">{p.id === 'ldap'
                  ? (ldapConfigured ? 'DOCKERPILOT_LDAP_URL definido, mas o login por LDAP ainda não está disponível' : 'Login por LDAP ainda não está disponível')
                  : (sso ? 'SSO ativo (issuer e client id definidos)' : 'Defina DOCKERPILOT_OIDC_ISSUER e DOCKERPILOT_OIDC_CLIENT_ID')}</p>
              </Card>
            ))}
          </div>
        </Section>
        <Section title="Segundo fator">
          <Card className="p-5">
            <p className="text-sm text-text-secondary">TOTP de 30 segundos no login local. A senha continua valendo; o código só é exigido depois que a conta registra o segredo. Passkeys ainda não entram no login.</p>
            <div className="mt-4 flex gap-2"><span className={mfa.includes('totp') ? 'badge-ok' : 'badge-neutral'}>TOTP</span><span className="badge-neutral">Passkey (em breve)</span></div>
          </Card>
        </Section>
      </PageInner>
    </PageShell>
  )
}
