export type ClientLanguage = 'bash' | 'powershell' | 'python' | 'node'

function bash(value: string) { return `'${value.replaceAll("'", "'\"'\"'")}'` }
function powershell(value: string) { return `'${value.replaceAll("'", "''")}'` }

export function clientSnippet(language: ClientLanguage, entry: string, target: string, country: string): string {
  const endpoint = new URL(entry)
  const destination = new URL(target)
  if (!['https:', 'http:'].includes(destination.protocol) || destination.username || destination.password) throw new Error('target')
  if (endpoint.username || endpoint.password || endpoint.search || endpoint.hash || (endpoint.pathname && endpoint.pathname !== '/')) throw new Error('entry')
  if (!['socks5h:', 'socks5:', 'http:', 'https:'].includes(endpoint.protocol)) throw new Error('entry')
  if (language === 'node' && !['http:', 'https:'].includes(endpoint.protocol)) throw new Error('nodeProxy')
  const cc = country.trim().toUpperCase()
  if (cc && !/^[A-Z]{2}$/.test(cc)) throw new Error('country')
  const username = cc ? `astroxy;cc=${cc}` : 'astroxy'
  const args = cc ? ` --cc ${cc}` : ''
  if (language === 'bash') return `astroxy exec --entry ${bash(entry)}${args} -- curl ${bash(target)}`
  if (language === 'powershell') return `astroxy exec --entry ${powershell(entry)}${args} -- curl.exe ${powershell(target)}`
  if (language === 'python') return `# pip install "requests[socks]"\nimport os\nfrom urllib.parse import quote, urlsplit, urlunsplit\nimport requests\n\nu = urlsplit(${JSON.stringify(entry)})\nusername = ${JSON.stringify(username)}\nauth = quote(username, safe="") + ":" + quote(os.environ["ASTROXY_KEY"], safe="")\nproxy = urlunsplit((u.scheme, auth + "@" + u.netloc, "", "", ""))\nwith requests.Session() as session:\n    session.trust_env = False\n    response = session.get(${JSON.stringify(target)}, proxies={"http": proxy, "https": proxy}, timeout=30)\n    response.raise_for_status()\n    print(response.text)`
  return `// npm install undici\n// Save as request.mjs\nimport { fetch, ProxyAgent } from 'undici'\n\nif (!process.env.ASTROXY_KEY) throw new Error('Set ASTROXY_KEY first')\nconst token = 'Basic ' + Buffer.from(${JSON.stringify(username)} + ':' + process.env.ASTROXY_KEY).toString('base64')\nconst agent = new ProxyAgent({ uri: ${JSON.stringify(entry)}, token, proxyTunnel: true })\ntry {\n  const response = await fetch(${JSON.stringify(target)}, { dispatcher: agent, signal: AbortSignal.timeout(30000) })\n  console.log(response.status, await response.text())\n} finally {\n  await agent.close()\n}`
}
