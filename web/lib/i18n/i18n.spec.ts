import { describe, it, expect } from 'vitest'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { zhCN } from '@/lib/i18n/zh-CN'
import { en } from '@/lib/i18n/en'

// ---- helpers ----------------------------------------------------------------

// flattenDict turns the nested dictionary object into a set of dot-path keys.
function flattenDict(dict: Record<string, unknown>, prefix = ''): Set<string> {
  const out = new Set<string>()
  for (const [k, v] of Object.entries(dict)) {
    const path = prefix ? `${prefix}.${k}` : k
    if (v && typeof v === 'object') {
      for (const leaf of flattenDict(v as Record<string, unknown>, path)) out.add(leaf)
    } else {
      out.add(path)
    }
  }
  return out
}

// collectTKeys scans every .tsx/.ts source file (excluding node_modules, .next,
// out) for t('...') calls AND `*Key: '...'` data attributes (e.g.
// `labelKey: 'quickActions.probeLabel'` — these are resolved through
// t(action.labelKey) at runtime) and returns the set of keys used.
function collectTKeys(): Set<string> {
  const keys = new Set<string>()
  const walk = (dir: string) => {
    for (const e of readdirSync(dir)) {
      if (e === 'node_modules' || e === '.next' || e === 'out') continue
      const p = join(dir, e)
      if (statSync(p).isDirectory()) {
        walk(p)
      } else if (e.endsWith('.tsx') || e.endsWith('.ts')) {
        if (e === 'i18n.spec.ts' || e === 'index.tsx') continue
        const src = readFileSync(p, 'utf8')
        const re = /t\('([\w.]+)'|(\w+Key|\w+nameKey)\s*:\s*'([\w.]+)'/g
        let m: RegExpExecArray | null
        while ((m = re.exec(src))) {
          const key = m[1] ?? m[3]
          // Only dot-paths are i18n keys; bare names are local vars.
          if (key.includes('.')) keys.add(key)
        }
      }
    }
  }
  walk(join(process.cwd()))
  return keys
}

// placeholders extracts {var} names from a translated value.
function placeholders(str: string): Set<string> {
  const set = new Set<string>()
  const re = /\{(\w+)\}/g
  let m: RegExpExecArray | null
  while ((m = re.exec(str))) set.add(m[1])
  return set
}

// collectTCalls scans sources for `t('key', { vars })` call sites and returns
// key -> variable names supplied.
function collectTCalls(): Map<string, Set<string>> {
  const calls = new Map<string, Set<string>>()
  const walk = (dir: string) => {
    for (const e of readdirSync(dir)) {
      if (e === 'node_modules' || e === '.next' || e === 'out') continue
      const p = join(dir, e)
      if (statSync(p).isDirectory()) {
        walk(p)
      } else if (e.endsWith('.tsx') || e.endsWith('.ts')) {
        if (e === 'i18n.spec.ts' || e === 'index.tsx') continue
        const src = readFileSync(p, 'utf8')
        const re = /t\('([\w.]+)',\s*\{([^}]*)\}\)/g
        let m: RegExpExecArray | null
        while ((m = re.exec(src))) {
          const [, key, vbody] = m
          const vars = new Set<string>()
          // Shorthand `{ healthy, total }` and named `{ healthy: x }` both
          // contain the var name as a bare word; collect every identifier.
          const vr = /\b([A-Za-z_]\w*)\b/g
          let v: RegExpExecArray | null
          while ((v = vr.exec(vbody))) vars.add(v[1])
          const existing = calls.get(key) ?? new Set<string>()
          for (const x of vars) existing.add(x)
          calls.set(key, existing)
        }
      }
    }
  }
  walk(join(process.cwd()))
  return calls
}

const zhKeys = flattenDict(zhCN as Record<string, unknown>)
const enKeys = flattenDict(en as Record<string, unknown>)
const usedKeys = collectTKeys()
const zhValues = collectValues(zhCN as Record<string, unknown>)
const enValues = collectValues(en as Record<string, unknown>)
const callVars = collectTCalls()

// collectValues flattens the dictionary to dot-path -> string value.
function collectValues(
  dict: Record<string, unknown>,
  prefix = '',
  out: Record<string, string> = {},
): Record<string, string> {
  for (const [k, v] of Object.entries(dict)) {
    const path = prefix ? `${prefix}.${k}` : k
    if (v && typeof v === 'object') {
      collectValues(v as Record<string, unknown>, path, out)
    } else {
      out[path] = String(v)
    }
  }
  return out
}

describe('i18n dictionaries', () => {
  it('zh-CN and en have identical key structure', () => {
    expect([...zhKeys].sort()).toEqual([...enKeys].sort())
  })

  it('every t() key exists in zh-CN', () => {
    const missing = [...usedKeys].filter((k) => !zhKeys.has(k))
    expect(missing).toEqual([])
  })

  it('every t() key exists in en', () => {
    const missing = [...usedKeys].filter((k) => !enKeys.has(k))
    expect(missing).toEqual([])
  })

  it('does not reference template-literal dynamic keys', () => {
    // Dynamic keys like t(`tier.${tier}`) must still resolve at runtime via
    // the dictionary; assert the known dynamic namespaces exist.
    for (const ns of ['status', 'tier', 'nodes.col_']) {
      const prefix = ns.replace(/\.$/, '')
      const hasAny = [...zhKeys].some((k) => k.startsWith(prefix))
      expect(hasAny, `no keys under ${prefix}`).toBe(true)
    }
  })

  it('zh and en values use identical placeholder names', () => {
    for (const key of zhKeys) {
      expect(
        [...placeholders(zhValues[key])].sort(),
        `${key} placeholder mismatch`,
      ).toEqual([...placeholders(enValues[key])].sort())
    }
  })

  it('every t() call supplies the variables its key needs', () => {
    for (const [key, vars] of callVars) {
      const needed = placeholders(zhValues[key] ?? '')
      const missing = [...needed].filter((n) => !vars.has(n))
      expect(missing, `${key} call missing vars`).toEqual([])
    }
  })
})
