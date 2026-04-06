import { useCallback, useEffect, useRef, useState } from 'react'

// ── Types ─────────────────────────────────────────────────────────────────────

interface Deployment {
  name: string
  namespace: string
  desired: number
  ready: number
  available: number
}

interface Bucket {
  name: string
  created: string
}

interface ChatMsg {
  role: 'user' | 'assistant'
  content: string
}

type Status = 'idle' | 'loading' | 'ok' | 'error'

// ── Fetch helpers ─────────────────────────────────────────────────────────────

async function fetchDeployments(ns: string): Promise<Deployment[]> {
  const q = ns ? `?namespace=${encodeURIComponent(ns)}` : ''
  const res = await fetch(`/k8s/api/deployments${q}`)
  if (!res.ok) throw new Error(`${res.status} ${res.statusText}`)
  return res.json()
}

async function fetchBuckets(): Promise<Bucket[]> {
  const res = await fetch('/aws/api/buckets')
  if (!res.ok) throw new Error(`${res.status} ${res.statusText}`)
  return res.json()
}

async function sendChat(message: string, history: ChatMsg[]): Promise<string> {
  const res = await fetch('/api/chat', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ message, history }),
  })
  if (!res.ok) throw new Error(`${res.status} ${res.statusText}`)
  const data: { reply: string } = await res.json()
  return data.reply
}

// ── App ───────────────────────────────────────────────────────────────────────

export default function App() {
  const [deployments, setDeployments] = useState<Deployment[]>([])
  const [buckets, setBuckets]         = useState<Bucket[]>([])
  const [k8sStatus, setK8sStatus]     = useState<Status>('idle')
  const [awsStatus, setAwsStatus]     = useState<Status>('idle')
  const [k8sError, setK8sError]       = useState('')
  const [awsError, setAwsError]       = useState('')
  const [namespace, setNamespace]     = useState('')

  const loadDeployments = useCallback(async () => {
    setK8sStatus('loading'); setK8sError('')
    try { setDeployments(await fetchDeployments(namespace)); setK8sStatus('ok') }
    catch (e) { setK8sError(String(e)); setK8sStatus('error') }
  }, [namespace])

  const loadBuckets = useCallback(async () => {
    setAwsStatus('loading'); setAwsError('')
    try { setBuckets(await fetchBuckets()); setAwsStatus('ok') }
    catch (e) { setAwsError(String(e)); setAwsStatus('error') }
  }, [])

  useEffect(() => { loadDeployments(); loadBuckets() }, [loadDeployments, loadBuckets])

  return (
    <div style={s.shell}>
      {/* header */}
      <header style={s.header}>
        <div>
          <div style={s.label}>infrastructure</div>
          <h1 style={s.title}>MCP Dashboard</h1>
        </div>
        <button style={s.btn} onClick={() => { loadDeployments(); loadBuckets() }}>refresh</button>
      </header>

      {/* data panels */}
      <div style={s.panels}>
        {/* k8s */}
        <section style={s.panel}>
          <div style={s.panelHead}>
            <div>
              <div style={s.label}>kubernetes</div>
              <div style={s.panelTitle}>Deployments</div>
            </div>
            <div style={s.row}>
              <Dot status={k8sStatus} />
              <input
                style={s.input}
                placeholder="namespace"
                value={namespace}
                onChange={e => setNamespace(e.target.value)}
                onKeyDown={e => e.key === 'Enter' && loadDeployments()}
              />
            </div>
          </div>
          {k8sStatus === 'error'   && <ErrBanner msg={k8sError} />}
          {k8sStatus === 'loading' && <Shimmer rows={4} cols={5} />}
          {k8sStatus === 'ok' && (
            deployments.length === 0 ? <Empty text="no deployments found" /> :
            <table style={s.table}>
              <thead><tr>{['name','namespace','desired','ready','available'].map(h =>
                <th key={h} style={s.th}>{h}</th>
              )}</tr></thead>
              <tbody>{deployments.map(d => (
                <tr key={`${d.namespace}/${d.name}`}>
                  <td style={s.td}>{d.name}</td>
                  <td style={{ ...s.td, color: 'var(--ink-muted)' }}>{d.namespace}</td>
                  <td style={{ ...s.td, textAlign: 'center' }}>{d.desired}</td>
                  <td style={{ ...s.td, textAlign: 'center' }}><Badge val={d.ready} total={d.desired} /></td>
                  <td style={{ ...s.td, textAlign: 'center' }}><Badge val={d.available} total={d.desired} /></td>
                </tr>
              ))}</tbody>
            </table>
          )}
        </section>

        {/* aws s3 */}
        <section style={{ ...s.panel, borderRight: 'none' }}>
          <div style={s.panelHead}>
            <div>
              <div style={s.label}>aws s3</div>
              <div style={s.panelTitle}>Buckets</div>
            </div>
            <Dot status={awsStatus} />
          </div>
          {awsStatus === 'error'   && <ErrBanner msg={awsError} />}
          {awsStatus === 'loading' && <Shimmer rows={4} cols={2} />}
          {awsStatus === 'ok' && (
            buckets.length === 0 ? <Empty text="no buckets found" /> :
            <table style={s.table}>
              <thead><tr>{['name','created'].map(h =>
                <th key={h} style={s.th}>{h}</th>
              )}</tr></thead>
              <tbody>{buckets.map(b => (
                <tr key={b.name}>
                  <td style={s.td}>{b.name}</td>
                  <td style={{ ...s.td, color: 'var(--ink-muted)' }}>{new Date(b.created).toLocaleDateString()}</td>
                </tr>
              ))}</tbody>
            </table>
          )}
        </section>
      </div>

      {/* agent chat */}
      <ChatPanel />
    </div>
  )
}

// ── Chat panel ────────────────────────────────────────────────────────────────

function ChatPanel() {
  const [history, setHistory]   = useState<ChatMsg[]>([])
  const [input, setInput]       = useState('')
  const [loading, setLoading]   = useState(false)
  const [error, setError]       = useState('')
  const bottomRef               = useRef<HTMLDivElement>(null)

  useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [history, loading])

  const send = async () => {
    const msg = input.trim()
    if (!msg || loading) return
    setInput('')
    setError('')
    const next: ChatMsg[] = [...history, { role: 'user', content: msg }]
    setHistory(next)
    setLoading(true)
    try {
      const reply = await sendChat(msg, history)
      setHistory([...next, { role: 'assistant', content: reply }])
    } catch (e) {
      setError(String(e))
    } finally {
      setLoading(false)
    }
  }

  return (
    <div style={s.chat}>
      <div style={s.chatHead}>
        <div>
          <div style={s.label}>bedrock agent</div>
          <div style={s.panelTitle}>Ask about your infrastructure</div>
        </div>
        {history.length > 0 &&
          <button style={{ ...s.btn, fontSize: 10, padding: '4px 12px' }} onClick={() => { setHistory([]); setError('') }}>
            clear
          </button>
        }
      </div>

      <div style={s.chatBody}>
        {history.length === 0 && !loading && (
          <div style={s.chatEmpty}>
            <div style={{ ...s.label, marginBottom: 6 }}>suggestions</div>
            {[
              'List all deployments across every namespace',
              'Which deployments have unavailable replicas?',
              'How many S3 buckets do I have?',
            ].map(q => (
              <button key={q} style={s.suggestion} onClick={() => { setInput(q) }}>
                {q}
              </button>
            ))}
          </div>
        )}

        {history.map((m, i) => (
          <div key={i} style={m.role === 'user' ? s.userMsg : s.assistantMsg}>
            <div style={s.msgRole}>{m.role}</div>
            <pre style={s.msgText}>{m.content}</pre>
          </div>
        ))}

        {loading && (
          <div style={s.assistantMsg}>
            <div style={s.msgRole}>assistant</div>
            <div style={s.thinking}>
              <span /><span /><span />
            </div>
          </div>
        )}

        {error && <ErrBanner msg={error} />}
        <div ref={bottomRef} />
      </div>

      <div style={s.chatInput}>
        <input
          style={{ ...s.input, flex: 1, fontSize: 13 }}
          placeholder="Ask the agent…"
          value={input}
          disabled={loading}
          onChange={e => setInput(e.target.value)}
          onKeyDown={e => e.key === 'Enter' && !e.shiftKey && send()}
        />
        <button style={{ ...s.btn, opacity: loading || !input.trim() ? 0.4 : 1 }} onClick={send} disabled={loading}>
          send
        </button>
      </div>

      <style>{`
        @keyframes blink { 0%,80%,100%{opacity:0.2} 40%{opacity:1} }
        @keyframes shimmer { 0%,100%{opacity:0.5} 50%{opacity:1} }
        @keyframes pulse { 0%,100%{opacity:1} 50%{opacity:0.2} }
      `}</style>
    </div>
  )
}

// ── Small components ──────────────────────────────────────────────────────────

function Dot({ status }: { status: Status }) {
  const color = status === 'ok' ? 'var(--green)' : status === 'error' ? 'var(--red)' : 'var(--ink-ghost)'
  return <div style={{
    width: 5, height: 5, borderRadius: '50%', background: color, flexShrink: 0,
    animation: status === 'loading' ? 'pulse 1.2s ease-in-out infinite' : undefined,
  }} />
}

function Badge({ val, total }: { val: number; total: number }) {
  const ok = val >= total
  return <span style={{
    fontSize: 9, fontWeight: 500, letterSpacing: '1.5px', textTransform: 'uppercase',
    color: ok ? 'var(--green)' : 'var(--amber)',
    background: ok ? 'var(--green-bg)' : 'var(--amber-bg)',
    padding: '2px 7px', borderRadius: 'var(--radius)',
  }}>{val}</span>
}

function ErrBanner({ msg }: { msg: string }) {
  return <div style={{
    padding: '10px 16px', fontSize: 11, color: 'var(--red)',
    background: 'var(--red-bg)', borderBottom: '1px solid var(--border-light)',
  }}>{msg}</div>
}

function Empty({ text }: { text: string }) {
  return <div style={{ padding: '32px 16px', textAlign: 'center', color: 'var(--ink-ghost)', fontSize: 11 }}>{text}</div>
}

function Shimmer({ rows, cols }: { rows: number; cols: number }) {
  return (
    <div style={{ padding: '12px 16px', display: 'flex', flexDirection: 'column', gap: 8 }}>
      {Array.from({ length: rows }).map((_, i) => (
        <div key={i} style={{ display: 'flex', gap: 12 }}>
          {Array.from({ length: cols }).map((_, j) => (
            <div key={j} style={{
              flex: j === 0 ? 2 : 1, height: 12, background: 'var(--bg-raised)',
              borderRadius: 'var(--radius)',
              animation: `shimmer 1.5s ease-in-out ${(i * cols + j) * 60}ms infinite`,
            }} />
          ))}
        </div>
      ))}
    </div>
  )
}

// ── Styles ────────────────────────────────────────────────────────────────────

const s: Record<string, React.CSSProperties> = {
  shell:       { minHeight: '100vh', display: 'flex', flexDirection: 'column' },
  header:      { display: 'flex', alignItems: 'flex-end', justifyContent: 'space-between', padding: '32px 40px 24px', borderBottom: '1px solid var(--border-light)' },
  label:       { fontSize: 9, fontWeight: 500, letterSpacing: '3px', textTransform: 'uppercase', color: 'var(--ink-muted)', marginBottom: 4 },
  title:       { fontFamily: 'var(--serif)', fontSize: 24, fontStyle: 'italic', fontWeight: 400 },
  btn:         { background: 'var(--ink)', color: 'var(--bg)', border: 'none', borderRadius: 'var(--radius)', fontFamily: 'var(--mono)', fontSize: 11, padding: '6px 16px', cursor: 'pointer' },
  row:         { display: 'flex', alignItems: 'center', gap: 10 },
  input:       { background: 'var(--bg-card)', border: '1px solid var(--border)', borderRadius: 'var(--radius)', fontFamily: 'var(--mono)', fontSize: 11, fontWeight: 300, color: 'var(--ink)', padding: '6px 10px', outline: 'none', width: 130 },

  panels:      { display: 'flex', borderBottom: '1px solid var(--border-light)' },
  panel:       { flex: 1, borderRight: '1px solid var(--border-light)', display: 'flex', flexDirection: 'column', minHeight: 260 },
  panelHead:   { display: 'flex', alignItems: 'center', justifyContent: 'space-between', padding: '20px 24px 16px', borderBottom: '1px solid var(--border-light)' },
  panelTitle:  { fontFamily: 'var(--serif)', fontStyle: 'italic', fontSize: 15, color: 'var(--ink)' },
  table:       { width: '100%', borderCollapse: 'collapse', fontSize: 12 },
  th:          { fontSize: 9, fontWeight: 500, letterSpacing: '2px', textTransform: 'uppercase', color: 'var(--ink-muted)', padding: '10px 24px', textAlign: 'left', borderBottom: '1px solid var(--border-light)', background: 'var(--bg)' },
  td:          { padding: '10px 24px', borderBottom: '1px solid var(--border-light)', verticalAlign: 'middle' },

  chat:        { display: 'flex', flexDirection: 'column', flex: 1 },
  chatHead:    { display: 'flex', alignItems: 'center', justifyContent: 'space-between', padding: '20px 24px 16px', borderBottom: '1px solid var(--border-light)' },
  chatBody:    { flex: 1, overflowY: 'auto', padding: '16px 24px', display: 'flex', flexDirection: 'column', gap: 16, minHeight: 240, maxHeight: 400 },
  chatEmpty:   { display: 'flex', flexDirection: 'column', gap: 8, margin: 'auto 0' },
  chatInput:   { display: 'flex', gap: 10, padding: '16px 24px', borderTop: '1px solid var(--border-light)' },

  userMsg:      { alignSelf: 'flex-end', maxWidth: '70%' },
  assistantMsg: { alignSelf: 'flex-start', maxWidth: '85%' },
  msgRole:      { fontSize: 9, fontWeight: 500, letterSpacing: '2px', textTransform: 'uppercase', color: 'var(--ink-muted)', marginBottom: 4 },
  msgText:      { fontFamily: 'var(--mono)', fontSize: 12, fontWeight: 300, whiteSpace: 'pre-wrap', lineHeight: 1.6, margin: 0, background: 'var(--bg-card)', border: '1px solid var(--border-light)', borderRadius: 'var(--radius)', padding: '10px 14px' },
  thinking:     { display: 'flex', gap: 4, padding: '14px', background: 'var(--bg-card)', border: '1px solid var(--border-light)', borderRadius: 'var(--radius)' } as React.CSSProperties,
  suggestion:   { textAlign: 'left', background: 'none', border: '1px solid var(--border)', borderRadius: 'var(--radius)', fontFamily: 'var(--mono)', fontSize: 11, fontWeight: 300, color: 'var(--ink-soft)', padding: '8px 12px', cursor: 'pointer' },
}
