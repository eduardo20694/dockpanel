// A small reader for .dockpilot.yml, enough to draw the steps while someone
// types. It only looks at what the step graph shows; the server does the real
// validation.

export interface LiteStep {
  name: string
  kind: 'run' | 'build' | 'deploy'
  line: number
  image?: string
  run?: string
  buildImage?: string
  push?: boolean
  deployType?: string
  target?: string
  only?: string[]
  timeout?: string
  artifacts?: number
}

const keyRE = /^(\s*)(-\s+)?([A-Za-z_][\w-]*)\s*:\s*(.*)$/

function unquote(v: string) {
  v = v.replace(/\s+#.*$/, '').trim()
  if ((v.startsWith('"') && v.endsWith('"')) || (v.startsWith("'") && v.endsWith("'"))) return v.slice(1, -1)
  return v
}

function inlineList(v: string): string[] | undefined {
  v = unquote(v)
  if (!v.startsWith('[') || !v.endsWith(']')) return undefined
  return v
    .slice(1, -1)
    .split(',')
    .map((s) => unquote(s))
    .filter(Boolean)
}

export function readSteps(yaml: string): LiteStep[] {
  const lines = yaml.split('\n')
  const steps: LiteStep[] = []
  let inSteps = false
  let itemIndent = -1
  let cur: LiteStep | null = null
  // While reading a step: inside a "run: |" block, or a block list.
  let inBlock = false
  let list: 'only' | 'artifacts' | '' = ''
  let keyIndent = -1

  const finish = () => {
    if (!cur) return
    if (!cur.name) cur.name = `${cur.kind}-${steps.length + 1}`
    steps.push(cur)
    cur = null
    inBlock = false
    list = ''
  }

  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i]
    if (!raw.trim() || raw.trim().startsWith('#')) continue
    const indent = raw.length - raw.trimStart().length
    if (indent === 0 && !(inSteps && raw.startsWith('-'))) {
      finish()
      inSteps = /^steps\s*:/.test(raw)
      itemIndent = -1
      continue
    }
    if (!inSteps) continue
    const m = keyRE.exec(raw)
    const dash = /^\s*-\s*/.exec(raw)
    if (dash && (itemIndent < 0 || indent === itemIndent)) {
      finish()
      itemIndent = indent
      keyIndent = dash[0].length
      cur = { name: '', kind: 'run', line: i + 1 }
      if (!m) continue
    }
    if (!cur) continue
    // Text of a "run: |" block.
    if (inBlock && indent > keyIndent) {
      if (!cur.run) cur.run = raw.trim()
      continue
    }
    inBlock = false
    if (list && /^\s*-\s+/.test(raw) && indent >= keyIndent) {
      const v = unquote(raw.replace(/^\s*-\s+/, ''))
      if (list === 'only') (cur.only ||= []).push(v)
      else cur.artifacts = (cur.artifacts || 0) + 1
      continue
    }
    list = ''
    if (!m) continue
    const keyCol = m[1].length + (m[2]?.length || 0)
    const key = m[3]
    const val = m[4]
    if (keyCol === keyIndent) {
      switch (key) {
        case 'name':
          cur.name = unquote(val)
          break
        case 'image':
          cur.image = unquote(val)
          break
        case 'run':
          if (/^[|>][-+]?\s*$/.test(val.trim())) inBlock = true
          else cur.run = unquote(val)
          break
        case 'timeout':
          cur.timeout = unquote(val)
          break
        case 'only': {
          const l = inlineList(val)
          if (l) cur.only = l
          else if (!val.trim()) list = 'only'
          else cur.only = [unquote(val)]
          break
        }
        case 'artifacts': {
          const l = inlineList(val)
          if (l) cur.artifacts = l.length
          else if (!val.trim()) list = 'artifacts'
          break
        }
        case 'build':
          cur.kind = 'build'
          break
        case 'deploy':
          cur.kind = 'deploy'
          break
      }
      continue
    }
    if (keyCol > keyIndent) {
      const v = unquote(val)
      if (cur.kind === 'build') {
        if (key === 'image') cur.buildImage = v
        if (key === 'push') cur.push = v === 'true'
      } else if (cur.kind === 'deploy') {
        if (key === 'type') cur.deployType = v
        if (['project', 'stack', 'service'].includes(key) && v) cur.target = v
        if (key === 'file' && !cur.target) cur.target = v
      }
    }
  }
  finish()
  return steps
}
