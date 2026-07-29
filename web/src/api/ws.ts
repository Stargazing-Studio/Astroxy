import type { WSMessage } from '@/types'

export type WSHandler = (msg: WSMessage) => void

export class WSClient {
  private ws: WebSocket | null = null
  private url: string
  private handlers = new Set<WSHandler>()
  private closedByUser = false
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null

  constructor(url = '/api/ws') {
    this.url = url
  }

  connect(): void {
    if (typeof WebSocket === 'undefined') return
    this.closedByUser = false
    let wsUrl = this.url
    if (typeof location !== 'undefined' && this.url.startsWith('/')) {
      const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
      wsUrl = `${proto}//${location.host}${this.url}`
    }
    try {
      this.ws = new WebSocket(wsUrl)
    } catch {
      this.scheduleReconnect()
      return
    }
    this.ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data) as WSMessage
        this.handlers.forEach((h) => h(msg))
      } catch {
        // ignore malformed
      }
    }
    this.ws.onclose = () => {
      if (!this.closedByUser) this.scheduleReconnect()
    }
    this.ws.onerror = () => {
      this.ws?.close()
    }
  }

  private scheduleReconnect(): void {
    if (this.reconnectTimer) return
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null
      this.connect()
    }, 3000)
  }

  on(handler: WSHandler): () => void {
    this.handlers.add(handler)
    return () => this.handlers.delete(handler)
  }

  close(): void {
    this.closedByUser = true
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
    this.ws?.close()
    this.ws = null
  }
}

export const wsClient = new WSClient()
