import { useEffect, useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { api } from '../api/client'
import type { GitCommit, GitRepo, RemoteRef, TreeEntry } from '../api/pipelineTypes'
import { PageShell, PageInner, PageHeader, Card, Btn, Modal, Field, Tabs, EmptyState } from '../components/ui'
import { ago, providerLabel, shortSha } from '../lib/pipelines'
import { IconSparkles } from '../components/icons'

type Tab = 'commits' | 'files' | 'refs' | 'compare'

export default function GitRepos() {
  const [repos, setRepos] = useState<GitRepo[]>([])
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [params, setParams] = useSearchParams()
  const [adding, setAdding] = useState(false)
  const [editing, setEditing] = useState<GitRepo | null>(null)
  const [revealed, setRevealed] = useState<{ repo: string; secret: string } | null>(null)

  function reload() {
    return api.cicd.repos().then((r) => {
      setRepos(r || [])
      setError('')
    }).catch((e: Error) => setError(e.message)).finally(() => setLoaded(true))
  }
  useEffect(() => {
    reload()
  }, [])

  const selectedId = params.get('repo') || repos[0]?.id || ''
  const selected = repos.find((r) => r.id === selectedId)

  function select(id: string) {
    setParams({ repo: id }, { replace: true })
  }

  return (
    <PageShell>
      <PageInner wide>
        <PageHeader
          large
          eyebrow="Código-fonte"
          title="Repositórios"
          description="Conecte repositórios do GitHub, GitLab, Gitea ou qualquer servidor git. Navegue por branches, commits e arquivos e receba webhooks assinados."
          action={<Btn label="Conectar repositório" variant="primary" onClick={() => setAdding(true)} />}
        />
        {error && <div role="alert" className="alert-danger mb-6">{error}</div>}

        {loaded && repos.length === 0 ? (
          <EmptyState
            title="Nenhum repositório conectado"
            description="Use HTTPS com token ou SSH com deploy key. A credencial fica cifrada e nunca volta pela API."
            action={<Btn label="Conectar repositório" variant="primary" onClick={() => setAdding(true)} />}
          />
        ) : (
          <div className="grid lg:grid-cols-[300px_minmax(0,1fr)] gap-6 items-start">
            <div className="space-y-2">
              {repos.map((r) => (
                <button key={r.id} type="button" className="repo-item" aria-current={r.id === selectedId} onClick={() => select(r.id)}>
                  <ProviderMark provider={r.provider} />
                  <span className="min-w-0 flex-1 text-left">
                    <span className="block truncate text-[13px] font-semibold text-text">{r.name}</span>
                    <span className="block truncate text-[11px] text-text-faint">{providerLabel[r.provider] || r.provider} · {r.defaultBranch}</span>
                  </span>
                  {r.lastError && <span className="w-2 h-2 rounded-full bg-danger shrink-0" title={r.lastError} />}
                </button>
              ))}
            </div>
            {selected && (
              <RepoDetail
                key={selected.id}
                repo={selected}
                revealed={revealed?.repo === selected.id ? revealed.secret : ''}
                onReveal={(secret) => setRevealed({ repo: selected.id, secret })}
                onEdit={() => setEditing(selected)}
                onDeleted={() => {
                  setParams({}, { replace: true })
                  reload()
                }}
                onChanged={reload}
              />
            )}
          </div>
        )}
      </PageInner>
      {adding && (
        <RepoDialog
          onClose={() => setAdding(false)}
          onSaved={(repo, secret) => {
            setAdding(false)
            if (secret) setRevealed({ repo: repo.id, secret })
            reload().then(() => select(repo.id))
          }}
        />
      )}
      {editing && (
        <RepoDialog
          repo={editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null)
            reload()
          }}
        />
      )}
    </PageShell>
  )
}

function ProviderMark({ provider }: { provider: string }) {
  const letter = ({ github: 'GH', gitlab: 'GL', gitea: 'GT' } as Record<string, string>)[provider] || 'G'
  return <span className={`provider-mark provider-${provider}`}>{letter}</span>
}

function RepoDetail({ repo, revealed, onReveal, onEdit, onDeleted, onChanged }: {
  repo: GitRepo
  revealed: string
  onReveal: (secret: string) => void
  onEdit: () => void
  onDeleted: () => void
  onChanged: () => void
}) {
  const [tab, setTab] = useState<Tab>('commits')
  const [refs, setRefs] = useState<RemoteRef[]>([])
  const [refsError, setRefsError] = useState('')
  const [ref, setRef] = useState(repo.defaultBranch)
  const [test, setTest] = useState<{ ok: boolean; error?: string; count: number } | null>(null)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const hookUrl = `${window.location.origin}${repo.webhookPath}`

  useEffect(() => {
    api.cicd.refs(repo.id).then((r) => {
      setRefs(r || [])
      setRefsError('')
    }).catch((e: Error) => setRefsError(e.message))
  }, [repo.id])

  async function runTest() {
    setBusy('test')
    setTest(null)
    try {
      const r = await api.cicd.testRepo(repo.id)
      setTest({ ok: r.ok, error: r.error, count: r.refs?.length || 0 })
      onChanged()
    } catch (e: any) {
      setTest({ ok: false, error: e.message, count: 0 })
    } finally {
      setBusy('')
    }
  }

  async function rotate() {
    if (!confirm('Gerar um novo segredo? O webhook atual para de ser aceito até você colar o novo no provedor.')) return
    setBusy('rotate')
    try {
      const r = await api.cicd.rotateSecret(repo.id)
      onReveal(r.webhookSecret)
      onChanged()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy('')
    }
  }

  async function remove() {
    if (!confirm(`Desconectar ${repo.name}? Pipelines deste repositório precisam ser apagados antes.`)) return
    try {
      await api.cicd.deleteRepo(repo.id)
      onDeleted()
    } catch (e: any) {
      setError(e.message)
    }
  }

  const branches = refs.filter((r) => r.type === 'branch')
  const tags = refs.filter((r) => r.type === 'tag')

  return (
    <div className="min-w-0 space-y-6">
      <Card className="p-6">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="min-w-0">
            <div className="flex items-center gap-3">
              <ProviderMark provider={repo.provider} />
              <h2 className="font-display text-xl font-semibold tracking-tight text-text truncate">{repo.name}</h2>
            </div>
            <div className="font-mono text-xs text-text-faint mt-2 break-all">{repo.url}</div>
          </div>
          <div className="flex flex-wrap gap-2">
            <Link to={`/cicd/pipelines/novo?repo=${encodeURIComponent(repo.id)}`} className="btn-primary btn-sm" title="O Dockpilot lê o repositório e monta os passos">
              <IconSparkles size={14} />
              Criar pipeline automática
            </Link>
            <Btn label={busy === 'test' ? 'Testando…' : 'Testar conexão'} size="sm" onClick={runTest} disabled={!!busy} />
            <Btn label="Editar" size="sm" onClick={onEdit} />
            <Btn label="Desconectar" size="sm" variant="danger" onClick={remove} />
          </div>
        </div>
        <div className="grid sm:grid-cols-4 gap-4 mt-6">
          <Info label="Provedor" value={providerLabel[repo.provider] || repo.provider} />
          <Info label="Branch padrão" value={repo.defaultBranch} />
          <Info label="Credencial" value={repo.credentialSet ? `${repo.credentialKind === 'ssh' ? 'chave SSH' : 'token'}${repo.credentialEncrypted ? ' · cifrada' : ''}` : 'pública'} />
          <Info label="Último fetch" value={ago(repo.lastFetchAt)} />
        </div>
        {test && (
          <div role="status" className={`${test.ok ? 'alert-success' : 'alert-danger'} mt-5`}>
            <span>{test.ok ? `Conectou. ${test.count} branch(es) e tag(s) no remoto.` : test.error}</span>
          </div>
        )}
        {!test && repo.lastError && <div role="alert" className="alert-danger mt-5"><span className="font-mono text-xs break-all">{repo.lastError}</span></div>}
        {error && <div role="alert" className="alert-danger mt-5">{error}</div>}

        <div className="webhook-box mt-6">
          <div className="flex flex-wrap items-center justify-between gap-3 mb-2">
            <div className="section-title mb-0">Webhook</div>
            <Btn label={busy === 'rotate' ? 'Gerando…' : 'Novo segredo'} size="sm" variant="ghost" onClick={rotate} disabled={!!busy} />
          </div>
          <CopyRow label="URL" value={hookUrl} />
          {revealed ? (
            <>
              <CopyRow label="Segredo" value={revealed} />
              <p className="text-xs text-tone-warning mt-2">Copie agora: o segredo não aparece de novo.</p>
            </>
          ) : (
            <p className="text-xs text-text-faint mt-2">
              {repo.webhookSecretSet ? 'Segredo definido.' : 'Sem segredo.'} Eventos aceitos: push, tag e pull/merge request. No GitHub use content type JSON.
            </p>
          )}
        </div>
      </Card>

      <div>
        <div className="flex flex-wrap items-center justify-between gap-3 mb-4">
          <Tabs<Tab>
            value={tab}
            onChange={setTab}
            items={[
              { id: 'commits', label: 'Commits' },
              { id: 'files', label: 'Arquivos' },
              { id: 'refs', label: 'Branches e tags', count: refs.length },
              { id: 'compare', label: 'Comparar' },
            ]}
          />
          {(tab === 'commits' || tab === 'files') && (
            <select className="input w-56" value={ref} onChange={(e) => setRef(e.target.value)} aria-label="Ref">
              {branches.length === 0 && <option value={ref}>{ref}</option>}
              {branches.length > 0 && <optgroup label="Branches">{branches.map((b) => <option key={b.name} value={b.name}>{b.name}</option>)}</optgroup>}
              {tags.length > 0 && <optgroup label="Tags">{tags.map((t) => <option key={t.name} value={t.name}>{t.name}</option>)}</optgroup>}
            </select>
          )}
        </div>
        {refsError && <div role="alert" className="alert-danger mb-4"><span className="font-mono text-xs break-all">{refsError}</span></div>}
        {tab === 'commits' && <Commits repoId={repo.id} gitRef={ref} />}
        {tab === 'files' && <Files repoId={repo.id} gitRef={ref} />}
        {tab === 'refs' && <Refs refs={refs} />}
        {tab === 'compare' && <Compare repoId={repo.id} refs={refs} defaultBranch={repo.defaultBranch} />}
      </div>
    </div>
  )
}

function Info({ label, value }: { label: string; value: string }) {
  return (
    <div className="min-w-0">
      <div className="text-[10px] font-bold uppercase tracking-[0.14em] text-text-faint mb-1">{label}</div>
      <div className="text-[13px] font-medium text-text truncate">{value}</div>
    </div>
  )
}

function CopyRow({ label, value }: { label: string; value: string }) {
  const [copied, setCopied] = useState(false)
  return (
    <div className="copy-row">
      <span className="text-[11px] font-semibold text-text-faint w-16 shrink-0">{label}</span>
      <code className="flex-1 min-w-0 truncate font-mono text-xs text-text">{value}</code>
      <button
        type="button"
        className="btn-ghost btn-sm"
        onClick={() => {
          navigator.clipboard?.writeText(value).then(() => {
            setCopied(true)
            setTimeout(() => setCopied(false), 1500)
          })
        }}
      >
        {copied ? 'Copiado' : 'Copiar'}
      </button>
    </div>
  )
}

function Commits({ repoId, gitRef }: { repoId: string; gitRef: string }) {
  const [list, setList] = useState<GitCommit[]>([])
  const [more, setMore] = useState(true)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)

  function load(skip: number) {
    setLoading(true)
    api.cicd.commits(repoId, gitRef, 30, skip)
      .then((c) => {
        setList((prev) => (skip ? [...prev, ...(c || [])] : c || []))
        setMore((c || []).length === 30)
        setError('')
      })
      .catch((e: Error) => setError(e.message))
      .finally(() => setLoading(false))
  }
  useEffect(() => {
    setList([])
    load(0)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [repoId, gitRef])

  if (error) return <div role="alert" className="alert-danger"><span className="font-mono text-xs break-all">{error}</span></div>
  return (
    <Card className="overflow-hidden">
      <ol className="commit-list">
        {list.map((c) => (
          <li key={c.sha} className="commit">
            <span className="commit-dot" />
            <div className="min-w-0 flex-1">
              <div className="text-[13px] font-semibold text-text truncate">{c.subject}</div>
              <div className="text-[11px] text-text-faint mt-0.5">{c.author} · {ago(c.date)}{(c.parents?.length || 0) > 1 ? ' · merge' : ''}</div>
            </div>
            <span className="sha-chip">{c.short || shortSha(c.sha)}</span>
          </li>
        ))}
        {!loading && list.length === 0 && <li className="px-5 py-10 text-center text-sm text-text-muted">Nenhum commit nesta ref.</li>}
      </ol>
      {(more || loading) && (
        <div className="p-3 border-t border-border-subtle text-center">
          <Btn label={loading ? 'Carregando…' : 'Carregar mais'} size="sm" variant="ghost" onClick={() => load(list.length)} disabled={loading} />
        </div>
      )}
    </Card>
  )
}

function Files({ repoId, gitRef }: { repoId: string; gitRef: string }) {
  const [path, setPath] = useState('')
  const [entries, setEntries] = useState<TreeEntry[]>([])
  const [file, setFile] = useState<{ path: string; content: string; binary: boolean; truncated: boolean; size: number } | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    setPath('')
    setFile(null)
  }, [repoId, gitRef])

  useEffect(() => {
    api.cicd.tree(repoId, gitRef, path)
      .then((t) => {
        const list = [...(t.entries || [])].sort((a, b) => (a.type === b.type ? a.name.localeCompare(b.name) : a.type === 'dir' ? -1 : 1))
        setEntries(list)
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [repoId, gitRef, path])

  function open(e: TreeEntry) {
    if (e.type === 'dir') {
      setFile(null)
      setPath(e.path)
      return
    }
    if (e.type !== 'file') return
    api.cicd.file(repoId, gitRef, e.path).then(setFile).catch((err: Error) => setError(err.message))
  }

  const crumbs = useMemo(() => (path ? path.split('/') : []), [path])

  return (
    <Card className="overflow-hidden">
      <div className="px-5 py-3 border-b border-border-subtle flex flex-wrap items-center gap-1 text-[13px]">
        <button type="button" className="font-semibold text-text hover:underline" onClick={() => { setPath(''); setFile(null) }}>raiz</button>
        {crumbs.map((c, i) => (
          <span key={i} className="flex items-center gap-1">
            <span className="text-text-faint">/</span>
            <button type="button" className="font-semibold text-text hover:underline" onClick={() => { setPath(crumbs.slice(0, i + 1).join('/')); setFile(null) }}>{c}</button>
          </span>
        ))}
        {file && <><span className="text-text-faint">/</span><span className="text-text-muted">{file.path.split('/').pop()}</span></>}
      </div>
      {error && <div role="alert" className="alert-danger m-4"><span className="font-mono text-xs break-all">{error}</span></div>}
      {file ? (
        <div>
          <div className="px-5 py-2 text-[11px] text-text-faint border-b border-border-subtle flex justify-between">
            <span>{file.size.toLocaleString('pt-BR')} bytes{file.truncated ? ' · cortado em 512 KB' : ''}</span>
            <button type="button" className="font-semibold hover:text-text" onClick={() => setFile(null)}>voltar</button>
          </div>
          {file.binary ? <div className="p-8 text-center text-sm text-text-muted">Arquivo binário.</div> : <pre className="code-block code-block-flush">{file.content}</pre>}
        </div>
      ) : (
        <ul className="divide-y divide-border-subtle">
          {entries.map((e) => (
            <li key={e.path}>
              <button type="button" className="file-row" onClick={() => open(e)}>
                <span className={`file-icon ${e.type === 'dir' ? 'file-icon-dir' : ''}`} aria-hidden>
                  {e.type === 'dir' ? (
                    <svg viewBox="0 0 24 24" fill="currentColor"><path d="M3 6.5A2.5 2.5 0 015.5 4h3.6a2 2 0 011.6.8l1.1 1.4h6.7A2.5 2.5 0 0121 8.7v8.8a2.5 2.5 0 01-2.5 2.5h-13A2.5 2.5 0 013 17.5z" /></svg>
                  ) : (
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8"><path d="M14 3H7a2 2 0 00-2 2v14a2 2 0 002 2h10a2 2 0 002-2V8z" /><path d="M14 3v5h5" /></svg>
                  )}
                </span>
                <span className="flex-1 text-left truncate">{e.name}</span>
                {e.type === 'file' && e.size !== undefined && <span className="text-[11px] text-text-faint tabular-nums">{fmtSize(e.size)}</span>}
                {e.type === 'submodule' && <span className="text-[11px] text-text-faint">submódulo</span>}
              </button>
            </li>
          ))}
          {entries.length === 0 && !error && <li className="px-5 py-10 text-center text-sm text-text-muted">Pasta vazia.</li>}
        </ul>
      )}
    </Card>
  )
}

function fmtSize(n: number) {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

function Refs({ refs }: { refs: RemoteRef[] }) {
  return (
    <Card className="overflow-hidden">
      <table className="data-table">
        <thead><tr><th>Nome</th><th>Tipo</th><th className="text-right">Commit</th></tr></thead>
        <tbody>
          {refs.map((r) => (
            <tr key={`${r.type}:${r.name}`}>
              <td className="font-semibold">{r.name}</td>
              <td><span className="ref-chip">{r.type === 'tag' ? 'tag' : 'branch'}</span></td>
              <td className="text-right"><span className="sha-chip">{shortSha(r.commit)}</span></td>
            </tr>
          ))}
          {refs.length === 0 && <tr><td colSpan={3} className="text-center text-text-muted py-10">Nenhuma ref encontrada.</td></tr>}
        </tbody>
      </table>
    </Card>
  )
}

function Compare({ repoId, refs, defaultBranch }: { repoId: string; refs: RemoteRef[]; defaultBranch: string }) {
  const names = refs.map((r) => r.name)
  const [base, setBase] = useState(defaultBranch)
  const [head, setHead] = useState(names.find((n) => n !== defaultBranch) || defaultBranch)
  const [res, setRes] = useState<{ commits: GitCommit[] | null; stat: string } | null>(null)
  const [error, setError] = useState('')

  async function run(e: React.FormEvent) {
    e.preventDefault()
    setRes(null)
    setError('')
    try {
      setRes(await api.cicd.compare(repoId, base, head))
    } catch (err: any) {
      setError(err.message)
    }
  }

  return (
    <Card className="p-5">
      <form onSubmit={run} className="flex flex-wrap items-end gap-3 mb-4">
        <Field label="Base" className="w-52">
          <input className="input" list="git-refs" value={base} onChange={(e) => setBase(e.target.value)} />
        </Field>
        <span className="pb-3 text-text-faint">←</span>
        <Field label="Comparar" className="w-52">
          <input className="input" list="git-refs" value={head} onChange={(e) => setHead(e.target.value)} />
        </Field>
        <datalist id="git-refs">{names.map((n) => <option key={n} value={n} />)}</datalist>
        <Btn label="Comparar" variant="primary" type="submit" />
      </form>
      {error && <div role="alert" className="alert-danger"><span className="font-mono text-xs break-all">{error}</span></div>}
      {res && (
        <div className="space-y-4">
          <div className="text-sm text-text-secondary"><strong className="text-text">{res.commits?.length || 0}</strong> commit(s) em {head} que não estão em {base}.</div>
          <ol className="commit-list rounded-xl ring-1 ring-border-subtle">
            {(res.commits || []).map((c) => (
              <li key={c.sha} className="commit">
                <span className="commit-dot" />
                <div className="min-w-0 flex-1">
                  <div className="text-[13px] font-semibold text-text truncate">{c.subject}</div>
                  <div className="text-[11px] text-text-faint mt-0.5">{c.author} · {ago(c.date)}</div>
                </div>
                <span className="sha-chip">{c.short}</span>
              </li>
            ))}
          </ol>
          {res.stat && <pre className="code-block">{res.stat}</pre>}
        </div>
      )}
    </Card>
  )
}

function RepoDialog({ repo, onClose, onSaved }: { repo?: GitRepo; onClose: () => void; onSaved: (repo: GitRepo, secret?: string) => void }) {
  const [url, setUrl] = useState(repo?.url || '')
  const [name, setName] = useState(repo?.name || '')
  const [branch, setBranch] = useState(repo?.defaultBranch || '')
  const [provider, setProvider] = useState(repo?.provider || '')
  const [apiUrl, setApiUrl] = useState(repo?.apiUrl || '')
  const [username, setUsername] = useState(repo?.username || '')
  const [credential, setCredential] = useState('')
  const [clearCred, setClearCred] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const ssh = /^(ssh:\/\/|[A-Za-z0-9._-]+@[^:]+:)/.test(url)

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    const body = {
      url: url.trim(), name: name.trim(), defaultBranch: branch.trim(), provider, apiUrl: apiUrl.trim(), username: username.trim(),
      credential: clearCred ? '' : credential ? credential : undefined,
    }
    try {
      if (repo) {
        onSaved(await api.cicd.updateRepo(repo.id, body))
      } else {
        const r = await api.cicd.createRepo(body)
        onSaved(r.repo, r.webhookSecret)
      }
    } catch (err: any) {
      setError(err.message)
      setBusy(false)
    }
  }

  return (
    <Modal title={repo ? `Editar ${repo.name}` : 'Conectar repositório'} onClose={onClose} wide>
      <form onSubmit={submit} className="space-y-4">
        <Field label="URL do repositório" hint="https://github.com/org/app.git ou git@github.com:org/app.git">
          <input className="input" value={url} onChange={(e) => setUrl(e.target.value)} required autoFocus placeholder="https://github.com/acme/api.git" />
        </Field>
        <div className="grid sm:grid-cols-3 gap-4">
          <Field label="Nome" hint="Em branco usa o nome do repositório.">
            <input className="input" value={name} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label="Branch padrão">
            <input className="input" value={branch} onChange={(e) => setBranch(e.target.value)} placeholder="main" />
          </Field>
          <Field label="Provedor">
            <select className="input" value={provider} onChange={(e) => setProvider(e.target.value)}>
              <option value="">detectar</option>
              <option value="github">GitHub</option>
              <option value="gitlab">GitLab</option>
              <option value="gitea">Gitea / Forgejo</option>
              <option value="generic">outro</option>
            </select>
          </Field>
        </div>
        <div className="grid sm:grid-cols-2 gap-4">
          <Field label="Usuário" hint={ssh ? 'Não usado com SSH.' : 'Opcional. GitLab aceita oauth2.'}>
            <input className="input" value={username} onChange={(e) => setUsername(e.target.value)} disabled={ssh} />
          </Field>
          <Field label="API do provedor" hint="Só para GitLab/Gitea próprios. Usada no status do commit.">
            <input className="input" value={apiUrl} onChange={(e) => setApiUrl(e.target.value)} placeholder="https://git.empresa.com/api/v4" />
          </Field>
        </div>
        <Field label={ssh ? 'Chave SSH privada (deploy key)' : 'Token de acesso'} hint={repo?.credentialSet ? 'Em branco mantém a credencial atual.' : 'Em branco para repositório público.'}>
          {ssh ? (
            <textarea className="input code-input" rows={5} value={credential} onChange={(e) => setCredential(e.target.value)} placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" spellCheck={false} />
          ) : (
            <input className="input" type="password" value={credential} onChange={(e) => setCredential(e.target.value)} autoComplete="off" />
          )}
        </Field>
        {repo?.credentialSet && (
          <label className="flex items-center gap-2 text-xs text-text-muted">
            <input type="checkbox" checked={clearCred} onChange={(e) => setClearCred(e.target.checked)} /> Remover a credencial salva
          </label>
        )}
        {error && <div role="alert" className="alert-danger">{error}</div>}
        <div className="flex justify-end gap-2 pt-2">
          <Btn label="Cancelar" variant="ghost" onClick={onClose} />
          <Btn label={busy ? 'Salvando…' : repo ? 'Salvar' : 'Conectar'} variant="primary" type="submit" disabled={busy} />
        </div>
      </form>
    </Modal>
  )
}
