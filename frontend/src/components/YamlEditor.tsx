// The YAML editor: CodeMirror with YAML highlighting, completion for the
// .dockpilot.yml schema (pipelines) and the server's validation on each line.
// The Swarm stack editor uses it for compose, without the pipeline keys.
// Loaded on demand (React.lazy) so the editor only costs when it is opened.

import { useEffect, useRef } from 'react'
import { EditorState, type Extension } from '@codemirror/state'
import {
  EditorView,
  keymap,
  lineNumbers,
  highlightActiveLine,
  highlightActiveLineGutter,
  drawSelection,
  placeholder as placeholderExt,
} from '@codemirror/view'
import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands'
import { yaml } from '@codemirror/lang-yaml'
import { syntaxHighlighting, indentOnInput, bracketMatching, foldGutter, foldKeymap, indentUnit } from '@codemirror/language'
import { classHighlighter } from '@lezer/highlight'
import {
  autocompletion,
  closeBrackets,
  closeBracketsKeymap,
  completionKeymap,
  snippetCompletion,
  type Completion,
  type CompletionContext,
  type CompletionResult,
} from '@codemirror/autocomplete'
import { linter, lintGutter, type Diagnostic } from '@codemirror/lint'
import { highlightSelectionMatches, searchKeymap } from '@codemirror/search'

export interface LintIssue {
  line?: number
  message: string
}

interface Props {
  value: string
  onChange: (v: string) => void
  /** Checks the document; problems with a line are underlined there. */
  lint?: (doc: string) => Promise<LintIssue[]>
  placeholder?: string
  minHeight?: number
  ariaLabel?: string
  /** Moves the cursor to this line when it changes. */
  focusLine?: { line: number; at: number }
  /** Completion for the .dockpilot.yml keys; off for other documents (compose). */
  completion?: boolean
}

// ── schema ────────────────────────────────────────────────────────────────

type Key = { label: string; info: string; kind?: 'map' | 'list' | 'block' | 'scalar' }

const TOP: Key[] = [
  { label: 'env', info: 'Variáveis de ambiente de todos os passos', kind: 'map' },
  { label: 'steps', info: 'Os passos, em ordem; o primeiro que falhar para a execução', kind: 'list' },
]
const STEP: Key[] = [
  { label: 'name', info: 'Nome do passo (único)' },
  { label: 'image', info: 'Imagem do container do passo run' },
  { label: 'run', info: 'Comandos (sh) rodados em /workspace', kind: 'block' },
  { label: 'env', info: 'Variáveis só deste passo', kind: 'map' },
  { label: 'artifacts', info: 'Pastas que seguem para os próximos passos', kind: 'list' },
  { label: 'build', info: 'Constrói uma imagem com docker build', kind: 'map' },
  { label: 'deploy', info: 'Deploy com compose (Docker) ou stack/service (Swarm)', kind: 'map' },
  { label: 'only', info: 'Globs de branch, tag ou pr-N em que o passo roda', kind: 'list' },
  { label: 'timeout', info: 'Limite do passo (padrão 30m, máx. 6h)' },
]
const BUILD: Key[] = [
  { label: 'context', info: 'Pasta do contexto (padrão .)' },
  { label: 'dockerfile', info: 'Caminho do Dockerfile, a partir da raiz' },
  { label: 'image', info: 'Nome da imagem, sem tag (registry/org/app)' },
  { label: 'tags', info: 'Tags; padrão {{short}}', kind: 'list' },
  { label: 'args', info: 'Build args', kind: 'map' },
  { label: 'target', info: 'Estágio do Dockerfile multi-stage' },
  { label: 'platform', info: 'Ex.: linux/amd64,linux/arm64' },
  { label: 'push', info: 'Envia ao registry (REGISTRY_USERNAME/PASSWORD no cofre)' },
  { label: 'noCache', info: 'Ignora o cache do build' },
]
const DEPLOY: Key[] = [
  { label: 'type', info: 'compose (Docker) · stack ou service (Swarm)' },
  { label: 'file', info: 'docker-compose.yml ou docker-stack.yml' },
  { label: 'project', info: 'Projeto compose (padrão: nome da pipeline)' },
  { label: 'stack', info: 'Nome da stack no Swarm' },
  { label: 'service', info: 'Serviço do Swarm que recebe a imagem nova' },
  { label: 'image', info: 'Imagem do deploy (padrão: a última construída)' },
  { label: 'healthTimeout', info: 'Segundos (60) ou duração (2m) para ficar saudável' },
]

const VALUES: Record<string, string[]> = {
  type: ['compose', 'stack', 'service'],
  push: ['true', 'false'],
  noCache: ['true', 'false'],
  healthTimeout: ['60', '120', '2m', '5m'],
  timeout: ['10m', '30m', '1h'],
  platform: ['linux/amd64', 'linux/arm64', 'linux/amd64,linux/arm64'],
}
const IMAGES = [
  'node:22-alpine', 'node:20-alpine', 'oven/bun:1-alpine', 'golang:1.25', 'python:3.12-slim', 'rust:1',
  'maven:3-eclipse-temurin-21', 'eclipse-temurin:21-jdk', 'composer:2', 'ruby:3.3', 'mcr.microsoft.com/dotnet/sdk:8.0',
  'alpine:3.20', 'busybox:1.36', 'docker:27-cli',
]
const VARS: [string, string][] = [
  ['sha', 'commit completo'], ['short', 'commit curto (7)'], ['ref', 'branch, tag ou pr-N'], ['branch', 'branch'],
  ['tag', 'tag do git, se houver'], ['run', 'número da execução'], ['pipeline', 'nome da pipeline'], ['image', 'última imagem construída'],
]

const STEP_TEMPLATES = [
  { label: '- passo run', detail: 'testes, lint, scripts', boost: 2, body: '- name: ${testes}\n  image: ${node:22-alpine}\n  run: |\n    ${npm ci && npm test}' },
  { label: '- passo build', detail: 'docker build (e push)', boost: 1, body: '- name: ${imagem}\n  build:\n    context: .\n    image: ${registry.example.com/org/app}\n    tags: ["{{short}}", "latest"]\n    push: ${false}' },
  { label: '- deploy compose', detail: 'Docker', boost: 0, body: '- name: ${produção}\n  only: [main]\n  deploy:\n    type: compose\n    file: ${docker-compose.yml}\n    project: ${app}\n    healthTimeout: 60' },
  { label: '- deploy stack', detail: 'Swarm', boost: 0, body: '- name: ${produção}\n  only: [main]\n  deploy:\n    type: stack\n    file: ${docker-stack.yml}\n    stack: ${app}\n    healthTimeout: 120' },
]

/** Whole steps. CodeMirror indents a snippet's lines to the current line. */
function stepSnippets(afterDash: boolean): Completion[] {
  return STEP_TEMPLATES.map((t) =>
    snippetCompletion(afterDash ? t.body.replace(/^- /, '') : t.body, {
      label: afterDash ? t.label.slice(2) : t.label,
      detail: t.detail,
      type: 'text',
      boost: t.boost,
    }),
  )
}

// ── context ───────────────────────────────────────────────────────────────

const lineKeyRE = /^(\s*)(-\s+)?([A-Za-z_][\w-]*)\s*:/

/** The mapping the cursor is in: top, step, build or deploy (or another key). */
function parentOf(ctx: CompletionContext, lineNo: number, col: number, itemHere: boolean): { parent: string; inItem: boolean } {
  const doc = ctx.state.doc
  let cur = col
  let inItem = itemHere
  for (let l = lineNo - 1; l >= 1; l--) {
    const text = doc.line(l).text
    if (!text.trim() || text.trim().startsWith('#')) continue
    const ind = text.length - text.trimStart().length
    const m = lineKeyRE.exec(text)
    const dashCol = m?.[2] ? m[1].length : -1
    const keyCol = m ? m[1].length + (m[2]?.length || 0) : ind
    if (m && m[2] && keyCol === cur && !inItem) {
      // A sibling inside the same list item: the list's parent is above it.
      inItem = true
      cur = dashCol
      continue
    }
    if (!m && /^\s*-\s/.test(text) && ind < cur && !inItem) {
      inItem = true
      cur = ind
      continue
    }
    if (m && keyCol < cur && !(m[2] && dashCol >= cur)) {
      if (m[2] && !inItem) {
        // "- name: x" above us with our column deeper: we are in that item's key.
        return { parent: m[3], inItem: false }
      }
      return { parent: m[3], inItem }
    }
  }
  return { parent: '', inItem }
}

function keysFor(parent: string, inItem: boolean): Key[] {
  if (parent === '') return TOP
  if (parent === 'steps' && inItem) return STEP
  if (parent === 'build') return BUILD
  if (parent === 'deploy') return DEPLOY
  return []
}

function complete(ctx: CompletionContext): CompletionResult | null {
  const line = ctx.state.doc.lineAt(ctx.pos)
  const before = line.text.slice(0, ctx.pos - line.from)

  // {{variable}}
  const tpl = /\{\{(\w*)$/.exec(before)
  if (tpl) {
    return {
      from: ctx.pos - tpl[1].length,
      options: VARS.map(([v, info]) => ({ label: v, detail: info, type: 'variable', apply: `${v}}}` })),
      validFor: /^\w*$/,
    }
  }

  // key: value
  const kv = /^(\s*)(-\s+)?([A-Za-z_][\w-]*)\s*:\s*([^#]*)$/.exec(before)
  if (kv) {
    const key = kv[3]
    const typed = kv[4]
    const from = ctx.pos - typed.length
    const col = kv[1].length + (kv[2]?.length || 0)
    const { parent } = parentOf(ctx, line.number, col, !!kv[2])
    let values: string[] | undefined = VALUES[key]
    if (key === 'image' && parent !== 'build' && parent !== 'deploy') values = IMAGES
    if (key === 'only') values = ['[main]', '[main, "release/*"]', '["v*"]']
    if (key === 'tags' && parent === 'build') values = ['["{{short}}", "latest"]', '["{{short}}", "{{tag}}"]']
    if (key === 'type' && parent !== 'deploy') values = undefined
    if (!values) return null
    if (!ctx.explicit && typed === '' && !/:\s$/.test(before)) return null
    return { from, options: values.map((v) => ({ label: v, type: 'constant' })), validFor: /^[\w.:/,"{}\[\] -]*$/ }
  }

  // A key being typed (or an empty line).
  const k = /^(\s*)(-\s*)?([A-Za-z_][\w-]*)?$/.exec(before)
  if (!k) return null
  const word = k[3] || ''
  if (!ctx.explicit && !word && !k[2]) return null
  const col = k[1].length + (k[2]?.length || 0)
  const { parent, inItem } = parentOf(ctx, line.number, col, !!k[2])
  const keys = keysFor(parent, inItem || !!k[2])
  const options: Completion[] = keys.map((key) => {
    const pad = ' '.repeat(col + 2)
    let apply: string
    switch (key.kind) {
      case 'map':
        apply = `${key.label}:\n${pad}`
        break
      case 'block':
        apply = `${key.label}: |\n${pad}`
        break
      case 'list':
        apply = key.label === 'steps' ? `${key.label}:\n  - ` : `${key.label}: []`
        break
      default:
        apply = `${key.label}: `
    }
    return { label: key.label, info: key.info, type: 'property', apply }
  })
  // Whole steps, offered where a step starts.
  if (parent === 'steps' && !word) {
    options.push(...stepSnippets(k[2] !== undefined))
  }
  if (options.length === 0) return null
  return { from: ctx.pos - word.length, options, validFor: /^[\w-]*$/ }
}

// ── theme ─────────────────────────────────────────────────────────────────

// The editor stays dark in both themes, like the log view.
const theme = EditorView.theme(
  {
    '&': { fontSize: '12.5px', backgroundColor: 'var(--c-terminal-bg)', color: '#dfe3ee', borderRadius: '14px' },
    '&.cm-focused': { outline: 'none' },
    '.cm-scroller': { lineHeight: '1.7' },
    '.cm-content': { padding: '12px 0', caretColor: '#a597ff' },
    '.cm-gutters': { backgroundColor: 'transparent', color: '#7e8599', border: 'none', paddingLeft: '6px' },
    '.cm-activeLineGutter': { backgroundColor: 'transparent', color: '#c3c8d6' },
    '.cm-activeLine': { backgroundColor: 'rgba(255, 255, 255, 0.035)' },
    '.cm-cursor': { borderLeftColor: '#a597ff', borderLeftWidth: '2px' },
    '&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground': { backgroundColor: 'rgba(139, 123, 255, 0.28)' },
    '.cm-matchingBracket': { backgroundColor: 'rgba(139, 123, 255, 0.22)', outline: 'none' },
    '.cm-selectionMatch': { backgroundColor: 'rgba(125, 211, 252, 0.12)' },
    '.cm-tooltip': { backgroundColor: '#141824', color: '#dfe3ee', border: '1px solid rgba(255, 255, 255, 0.1)', borderRadius: '10px', overflow: 'hidden', boxShadow: '0 18px 40px -12px rgba(0,0,0,.7)' },
    '.cm-tooltip-autocomplete > ul': { fontFamily: 'inherit', maxHeight: '16em' },
    '.cm-tooltip-autocomplete > ul > li': { padding: '3px 10px !important', lineHeight: '1.6' },
    '.cm-tooltip-autocomplete > ul > li[aria-selected]': { backgroundColor: 'rgba(139, 123, 255, 0.28)', color: '#ffffff' },
    '.cm-completionLabel': { color: '#e8e4ff' },
    '.cm-completionMatchedText': { textDecoration: 'none', color: '#c4bbff', fontWeight: '700' },
    '.cm-completionDetail': { color: '#7e8599', fontStyle: 'normal', marginLeft: '10px' },
    '.cm-completionInfo': { padding: '6px 10px', color: '#a6acbd', maxWidth: '320px' },
    '.cm-diagnostic': { padding: '6px 10px', borderLeftWidth: '3px' },
    '.cm-diagnostic-error': { borderLeftColor: '#fb7185' },
    '.cm-lintRange-error': { backgroundImage: 'none', textDecoration: 'underline wavy #fb7185', textUnderlineOffset: '4px', textDecorationSkipInk: 'none' },
    '.cm-lint-marker-error': { content: 'none' },
    '.cm-foldPlaceholder': { backgroundColor: 'rgba(255,255,255,.06)', border: 'none', color: '#a6acbd' },
    '.cm-placeholder': { color: '#7e8599' },
    '.cm-panels': { backgroundColor: '#0d1017', color: '#dfe3ee' },
  },
  { dark: true },
)

export default function YamlEditor({ value, onChange, lint, placeholder, minHeight = 360, ariaLabel, focusLine, completion = true }: Props) {
  const host = useRef<HTMLDivElement>(null)
  const view = useRef<EditorView | null>(null)
  const onChangeRef = useRef(onChange)
  const lintRef = useRef(lint)
  onChangeRef.current = onChange
  lintRef.current = lint

  useEffect(() => {
    if (!host.current) return
    const extensions: Extension[] = [
      lineNumbers(),
      foldGutter(),
      highlightActiveLineGutter(),
      history(),
      drawSelection(),
      indentOnInput(),
      bracketMatching(),
      closeBrackets(),
      highlightActiveLine(),
      highlightSelectionMatches(),
      indentUnit.of('  '),
      EditorState.tabSize.of(2),
      yaml(),
      syntaxHighlighting(classHighlighter),
      autocompletion({ override: completion ? [complete] : [], activateOnTyping: completion, icons: false }),
      lintGutter(),
      linter(
        async (v): Promise<Diagnostic[]> => {
          const fn = lintRef.current
          if (!fn) return []
          const doc = v.state.doc
          let issues: LintIssue[]
          try {
            issues = await fn(doc.toString())
          } catch {
            return []
          }
          return issues.map((is) => {
            const n = is.line && is.line >= 1 && is.line <= doc.lines ? is.line : 1
            const ln = doc.line(n)
            const lead = ln.text.length - ln.text.trimStart().length
            return { from: ln.from + lead, to: Math.max(ln.from + lead, ln.to), severity: 'error', message: is.message }
          })
        },
        { delay: 450 },
      ),
      keymap.of([...closeBracketsKeymap, ...defaultKeymap, ...searchKeymap, ...historyKeymap, ...foldKeymap, ...completionKeymap, indentWithTab]),
      theme,
      EditorView.updateListener.of((u) => {
        if (u.docChanged) onChangeRef.current(u.state.doc.toString())
      }),
      EditorView.contentAttributes.of({ 'aria-label': ariaLabel || 'Editor YAML', spellcheck: 'false' }),
    ]
    if (placeholder) extensions.push(placeholderExt(placeholder))
    const v = new EditorView({ parent: host.current, state: EditorState.create({ doc: value, extensions }) })
    view.current = v
    return () => {
      v.destroy()
      view.current = null
    }
    // The editor is created once; value changes are pushed in below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Text set from outside (example, generated pipeline).
  useEffect(() => {
    const v = view.current
    if (!v) return
    const cur = v.state.doc.toString()
    if (cur !== value) v.dispatch({ changes: { from: 0, to: cur.length, insert: value } })
  }, [value])

  useEffect(() => {
    const v = view.current
    if (!v || !focusLine) return
    const n = Math.min(Math.max(1, focusLine.line), v.state.doc.lines)
    const ln = v.state.doc.line(n)
    v.dispatch({ selection: { anchor: ln.from + (ln.text.length - ln.text.trimStart().length) }, scrollIntoView: true })
    v.focus()
  }, [focusLine])

  return <div ref={host} className="yaml-editor" style={{ minHeight }} />
}
