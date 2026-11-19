'use client'

import { useEffect, useState } from 'react'

export const defaultColumns = {
  name: true, protocol: true, region: true, status: true, latency: true,
  connections: false, success: false, failures: false, forward: false, quality: true, source: false,
}
type Columns = typeof defaultColumns
type View = { columns: Columns; compact: boolean }
const defaults: View = { columns: defaultColumns, compact: false }

function readView(key: string): View {
  try {
    const saved = JSON.parse(localStorage.getItem(key) || 'null')
    const columns = { ...defaultColumns }
    for (const name of Object.keys(columns) as (keyof Columns)[]) {
      if (typeof saved?.columns?.[name] === 'boolean') columns[name] = saved.columns[name]
    }
    columns.name = true
    return { columns, compact: saved?.compact === true }
  } catch { return defaults }
}

export function useNodeView(username: string) {
  const key = `astroxy:node-view:${encodeURIComponent(username)}`
  const [loaded, setLoaded] = useState<{ key: string; view: View } | null>(null)
  const view = loaded?.key === key ? loaded.view : defaults
  useEffect(() => { setLoaded({ key, view: username ? readView(key) : defaults }) }, [key, username])
  const update = (next: View) => {
    setLoaded({ key, view: next })
    if (username) {
      try { localStorage.setItem(key, JSON.stringify(next)) } catch { /* storage is optional */ }
    }
  }
  return {
    columns: view.columns,
    compact: view.compact,
    setColumn: (name: keyof Columns, visible: boolean) => update({ ...view, columns: { ...view.columns, [name]: visible, name: true } }),
    setCompact: (compact: boolean) => update({ ...view, compact }),
    reset: () => update(defaults),
  }
}
