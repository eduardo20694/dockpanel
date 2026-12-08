import { useState } from 'react'
import { webhookUrl, hookUrl } from '../../lib/cicd'

export function CopyField({ label, value, secret }: { label: string; value: string; secret?: boolean }) {
  const [copied, setCopied] = useState(false)
  const [shown, setShown] = useState(!secret)
  function copy() {
    navigator.clipboard?.writeText(value).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    })
  }
  return (
    <div>
      <div className="text-[11px] font-semibold uppercase tracking-wider text-text-faint mb-1">{label}</div>
      <div className="flex gap-2">
        <input className="input font-mono text-xs" readOnly value={shown ? value : '•'.repeat(Math.min(32, value.length))} onFocus={(e) => e.target.select()} />
        {secret && (
          <button type="button" className="btn-ghost btn-sm shrink-0" onClick={() => setShown(!shown)}>
            {shown ? 'Ocultar' : 'Mostrar'}
          </button>
        )}
        <button type="button" className="btn-outline btn-sm shrink-0" onClick={copy}>
          {copied ? 'Copiado' : 'Copiar'}
        </button>
      </div>
    </div>
  )
}

const providers = {
  github: {
    name: 'GitHub',
    steps: (preview?: boolean) => [
      'No repositório: Settings → Webhooks → Add webhook.',
      'Payload URL: a URL acima. Content type: application/json. Secret: o segredo.',
      preview ? 'Eventos: "Let me select individual events" → Pushes e Pull requests.' : 'Eventos: "Just the push event".',
      'Salve: o GitHub manda um ping e o Dockpilot responde "pong".',
    ],
  },
  gitlab: {
    name: 'GitLab',
    steps: (preview?: boolean) => [
      'No projeto: Settings → Webhooks → Add new webhook.',
      'URL: a URL acima. Secret token: o segredo.',
      preview ? 'Trigger: Push events e Merge request events.' : 'Trigger: Push events (pode filtrar pela branch).',
      'Desmarque nada de SSL: o painel precisa de HTTPS válido.',
    ],
  },
  gitea: {
    name: 'Gitea / Forgejo',
    steps: (preview?: boolean) => [
      'No repositório: Settings → Webhooks → Add webhook → Gitea (ou Forgejo).',
      'Target URL: a URL acima. POST content type: application/json. Secret: o segredo.',
      preview ? 'Eventos: Push e Pull Request.' : 'Eventos: Push.',
    ],
  },
  bitbucket: {
    name: 'Bitbucket',
    steps: (preview?: boolean) => [
      'No repositório: Repository settings → Webhooks → Add webhook.',
      'URL: a URL acima. Secret: o segredo (assinatura HMAC).',
      preview ? 'Triggers: Repository push e Pull request (created, updated, merged, declined).' : 'Triggers: Repository push.',
      'PRs de forks no Bitbucket nunca viram preview.',
    ],
  },
}

/** Where to paste the webhook, per Git provider. */
export default function WebhookHelp({ appId, secret, preview }: { appId: string; secret?: string; preview?: boolean }) {
  const [tab, setTab] = useState<keyof typeof providers>('github')
  return (
    <div className="card-bordered p-5 space-y-4">
      <div>
        <div className="font-semibold text-sm text-text">Webhook do repositório</div>
        <p className="text-xs text-text-muted mt-1">
          Cada push na branch de produção vira build e deploy{preview ? '; cada pull request ganha um preview' : ''}. A chamada é assinada com o
          segredo: sem ele, o Dockpilot recusa.
        </p>
      </div>
      <div className="grid md:grid-cols-2 gap-4">
        <CopyField label="URL" value={webhookUrl(appId)} />
        {secret ? (
          <CopyField label="Segredo (aparece só agora)" value={secret} secret />
        ) : (
          <div className="text-xs text-text-muted self-end pb-2">
            O segredo só aparece quando é criado. Perdeu? Gere outro abaixo e atualize no provedor.
          </div>
        )}
      </div>
      <div>
        <div className="flex flex-wrap gap-1.5 mb-3">
          {(Object.keys(providers) as (keyof typeof providers)[]).map((k) => (
            <button key={k} type="button" onClick={() => setTab(k)} className={`btn-outline btn-sm ${tab === k ? 'ring-1 ring-accent-border bg-gradient-brand-subtle' : ''}`}>
              {providers[k].name}
            </button>
          ))}
        </div>
        <ol className="list-decimal pl-5 space-y-1 text-sm text-text-secondary">
          {providers[tab].steps(preview).map((s) => (
            <li key={s}>{s}</li>
          ))}
        </ol>
      </div>
    </div>
  )
}

export function hookSnippets(appId: string, image?: string) {
  const url = hookUrl(appId)
  const repo = image ? image.split('@')[0].replace(/:[^/:]+$/, '') : ''
  const body = image ? `{"image":"${repo}:\${{ github.sha }}"}` : '{"commit":"${{ github.sha }}"}'
  const github = `# .github/workflows/deploy.yml
name: deploy
on:
  push:
    branches: [main]
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:${image ? `
      # … build e push de ${repo}:\${{ github.sha }} antes daqui` : ''}
      - name: Deploy no Dockpilot
        env:
          DOCKPILOT_HOOK: ${url}
          DOCKPILOT_TOKEN: \${{ secrets.DOCKPILOT_TOKEN }}
        run: |
          curl -fsSN -X POST "$DOCKPILOT_HOOK?wait=1" \\
            -H "Authorization: Bearer $DOCKPILOT_TOKEN" \\
            -H "Content-Type: application/json" \\
            -d '${body}' | tee deploy.log
          grep -q '^DOCKPILOT_STATUS=success' deploy.log`
  const glBody = image ? `{\\"image\\":\\"${repo}:$CI_COMMIT_SHA\\"}` : '{\\"commit\\":\\"$CI_COMMIT_SHA\\"}'
  const gitlab = `# .gitlab-ci.yml
deploy:
  stage: deploy
  image: curlimages/curl:8.11.1
  rules:
    - if: $CI_COMMIT_BRANCH == "main"
  script:
    - 'curl -fsSN -X POST "${url}?wait=1" -H "Authorization: Bearer $DOCKPILOT_TOKEN" -H "Content-Type: application/json" -d "${glBody}" | tee deploy.log'
    - grep -q '^DOCKPILOT_STATUS=success' deploy.log`
  const curl = `curl -fsSN -X POST "${url}?wait=1" \\
  -H "Authorization: Bearer $DOCKPILOT_TOKEN" \\
  -H "Content-Type: application/json" \\
  -d '${image ? `{"image":"${repo}:1.2.3"}` : '{"commit":"<sha opcional>"}'}'`
  return { github, gitlab, curl }
}
