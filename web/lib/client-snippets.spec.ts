import { expect, it } from 'vitest'
import { clientSnippet } from './client-snippets'

it('quotes command arguments and omits credentials from generated snippets', () => {
  const bash = clientSnippet('bash', 'socks5h://127.0.0.1:1080', "https://example.com/?x=a'b&y=$(exit)", 'jp')
  expect(bash).toContain('--cc JP -- curl')
  expect(bash).toContain(`a'"'"'b`)
  expect(clientSnippet('powershell', 'socks5h://127.0.0.1:1080', "https://example.com/?x=a'b", '')).toContain("a''b")
  expect(() => clientSnippet('bash', 'http://user:secret@localhost:8081', 'https://example.com', '')).toThrow()
})

it('uses explicit Node dispatcher and Python proxy dependencies', () => {
  expect(() => clientSnippet('node', 'socks5h://127.0.0.1:1080', 'https://example.com', '')).toThrow('nodeProxy')
  const node = clientSnippet('node', 'http://127.0.0.1:8081', 'https://example.com', 'US')
  expect(node).toContain('dispatcher: agent')
  expect(node).toContain('proxyTunnel: true')
  expect(node).toContain('agent.close()')
  const python = clientSnippet('python', 'socks5h://127.0.0.1:1080', 'https://example.com', '')
  expect(python).toContain('requests[socks]')
  expect(python).toContain('session.trust_env = False')
})
