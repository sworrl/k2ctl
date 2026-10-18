import { useEffect, useState } from 'react'
import { api, type ShareState } from '../api'

// Share my print status (docs/share.md): pair with a relay you host, choose what goes out,
// watch it go. Everything here is read from and written to /api/share; the secret key
// never comes back from the server, only "has_key".

function fmtAgo(iso: string): string {
  if (!iso || iso.startsWith('0001')) return 'never'
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000)
  if (s < 90) return `${Math.round(s)} s ago`
  if (s < 5400) return `${Math.round(s / 60)} min ago`
  return `${(s / 3600).toFixed(1)} h ago`
}

export default function ShareCard({ className = '' }: { className?: string }) {
  const [st, setSt] = useState<ShareState | null>(null)
  const [link, setLink] = useState('')
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState<string | null>(null)
  const [err, setErr] = useState<string | null>(null)

  const load = async () => { try { setSt(await api.share()); setErr(null) } catch (e) { setErr((e as Error).message) } }
  useEffect(() => { void load(); const t = setInterval(() => { void load() }, 5000); return () => clearInterval(t) }, [])

  const run = async (label: string, f: () => Promise<ShareState | { share: ShareState }>) => {
    setBusy(true); setMsg(null); setErr(null)
    try {
      const r = await f()
      setSt('share' in r ? r.share : r)
      setMsg(label)
    } catch (e) { setErr((e as Error).message) } finally { setBusy(false) }
  }
  const toggle = (key: 'enabled' | 'include_camera' | 'include_lapse' | 'include_model', on: boolean) =>
    run(on ? `${key.replace('include_', '')} on` : `${key.replace('include_', '')} off`, () => api.setShare({ [key]: on }))

  if (!st) return <div className={`card share ${className}`}><h2>Share my print status</h2><div className="msg">{err ?? 'Loading…'}</div></div>

  const paired = st.has_key && st.channel_id && st.relay_host
  const viewBase = st.relay_host ? `https://${st.relay_host.replace(/:\d+$/, '')}` : 'https://status.example.com'
  const snippet = paired
    ? `<div data-k2share="${viewBase}/c/${st.channel_id}" data-pubkey="${st.pubkey}" style="width:100%;aspect-ratio:16/9"></div>\n<script src="${viewBase}/widget.js" defer></script>`
    : ''
  const linkState = !st.enabled ? 'off' : !st.running ? 'starting' : st.transport ? st.transport : 'no ack yet'

  return (
    <div className={`card share ${className}`}>
      <h2>Share my print status <span>{paired ? (st.enabled ? `sharing · ${linkState}` : 'paired, off') : 'not paired'}</span></h2>
      <p className="muted" style={{ marginTop: 0 }}>
        A one-way feed to a relay you host, for a widget on your own website: the model growing, the camera,
        the timelapse so far, progress and time left. No file names, costs, addresses or controls ever leave
        the LAN; every frame is encrypted and signed by this printer. The relay cannot reach the printer.
      </p>

      {!paired ? (
        <div className="share-pair">
          <label className="muted">Paste the pairing link from <code>k2share channel new</code> on your server</label>
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
            <input className="search" style={{ flex: 1, minWidth: 260 }} placeholder="k2share2://status.example.com:8787/c_…#K_…" value={link} onChange={e => setLink(e.target.value)} />
            <button className="btn primary" disabled={busy || !link.trim()} onClick={() => run('paired', async () => { const r = await api.shareLink(link.trim()); setLink(''); return r })}>Pair</button>
          </div>
        </div>
      ) : (
        <>
          <dl className="kv">
            <dt>relay</dt><dd>{st.relay_host}</dd>
            <dt>channel</dt><dd>{st.channel_id}</dd>
            <dt>transport</dt><dd>{st.transport || '—'}</dd>
            <dt>last publish</dt><dd>{fmtAgo(st.last_publish)}</dd>
            <dt>last ack</dt><dd>{fmtAgo(st.last_ack)}</dd>
            <dt>sent this job</dt><dd>{st.sent.status} status · {st.sent.camera} camera · {st.sent.lapse} lapse · {st.sent.path} path</dd>
            {st.lost > 0 && <><dt>lost datagrams</dt><dd>{st.lost}</dd></>}
          </dl>
          <div style={{ display: 'flex', gap: 14, flexWrap: 'wrap', marginTop: 12 }}>
            {([['enabled', 'Sharing'], ['include_model', 'Model'], ['include_camera', 'Camera'], ['include_lapse', 'Timelapse']] as const).map(([k, label]) => (
              <label key={k} className={`switch ${st[k] ? 'on' : ''}`}>
                <input type="checkbox" checked={st[k]} disabled={busy} onChange={e => { void toggle(k, e.target.checked) }} />
                <span className="track"><span className="knob" /></span>{label}
              </label>
            ))}
          </div>
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', marginTop: 12 }}>
            <button className="btn small" disabled={busy || !st.enabled} onClick={() => run('status sent', () => api.shareTest())}>Send a test</button>
            <button className="btn small" disabled={busy || !snippet} onClick={() => { void navigator.clipboard?.writeText(snippet); setMsg('embed snippet copied') }}>Copy embed snippet</button>
            <button className="btn small danger" disabled={busy} onClick={() => { if (confirm('Forget the relay and its key? The widget stops updating.')) void run('unpaired', () => api.shareUnlink()) }}>Unpair</button>
          </div>
          <details style={{ marginTop: 10 }}>
            <summary className="muted">Embed snippet (with this printer's public key, so the widget verifies every frame)</summary>
            <pre className="snippet">{snippet}</pre>
          </details>
          {st.include_camera && <div className="msg warn" style={{ marginTop: 8 }}>The camera picture shows the room behind the printer as well as the print.</div>}
        </>
      )}
      {st.last_error && <div className="msg err" style={{ marginTop: 8 }}>relay: {st.last_error}</div>}
      {err && <div className="msg err" style={{ marginTop: 8 }}>{err}</div>}
      {msg && !err && <div className="msg" style={{ marginTop: 8 }}>{msg}</div>}
    </div>
  )
}
