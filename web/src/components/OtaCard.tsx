import { useEffect, useState } from 'react'
import { api, type OtaConfig, type OtaStatus } from '../api'

export default function OtaCard({ className = '', jobState }: { className?: string; jobState: string }) {
  const [st, setSt] = useState<OtaStatus | null>(null)
  const [cfg, setCfg] = useState<OtaConfig | null>(null)
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState<string | null>(null)
  const [err, setErr] = useState<string | null>(null)

  const printing = jobState === 'printing' || jobState === 'paused'

  const load = async () => {
    try {
      const r = await api.otaStatus()
      setSt(r.status)
      setCfg(r.config)
      setErr(null)
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  useEffect(() => {
    void load()
    const t = setInterval(() => { void load() }, 10000)
    return () => clearInterval(t)
  }, [])

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true); setMsg(null); setErr(null)
    try {
      await fn()
      await load()
      setMsg(label)
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const slotLabel = st?.active_slot ? st.active_slot.toUpperCase() : '—'

  return (
    <div className={`card ota ${className}`}>
      <h2>
        Firmware &amp; OTA
        <span>{st ? `v${st.current_version} · slot ${slotLabel} · ${st.phase}` : 'loading'}</span>
      </h2>

      {st?.pending_verification && (
        <div className="banner" style={{ marginBottom: 10 }}>
          Verifying new build v{st.pending_verification.target_version} on slot {st.pending_verification.to_slot.toUpperCase()} (attempt {st.pending_verification.attempts + 1}).
        </div>
      )}

      {err && <div className="msg" style={{ color: 'var(--bad, #f87171)', marginBottom: 8 }}>{err}</div>}
      {msg && <div className="msg" style={{ marginBottom: 8 }}>{msg}</div>}
      {st?.last_error && <div className="msg" style={{ color: 'var(--bad, #f87171)', marginBottom: 8 }}>{st.last_error}</div>}

      <dl className="kv">
        <dt>installed</dt><dd>v{st?.current_version ?? '—'}</dd>
        <dt>active slot</dt><dd>rootfs{slotLabel}</dd>
        <dt>channel</dt><dd>{cfg?.channel ?? 'stable'}</dd>
        <dt>last check</dt><dd>{st?.last_check ? new Date(st.last_check).toLocaleString() : 'never'}</dd>
      </dl>

      {st?.available && (
        <div style={{ marginTop: 10, padding: '10px 12px', borderRadius: 8, background: 'rgba(255,255,255,0.04)' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            <b>Update available: v{st.available.version}</b>
            <button
              className="btn primary"
              disabled={busy || printing}
              title={printing ? 'Disabled while printing or paused' : 'Download, flash inactive slot, and reboot'}
              onClick={() => {
                if (confirm(`Install firmware v${st.available!.version} into the inactive slot and reboot?`)) {
                  void run('OTA update started', () => api.otaApply(true))
                }
              }}
            >
              Install &amp; Reboot
            </button>
          </div>
          {st.available.notes && <pre style={{ margin: '8px 0 0', fontSize: 12, whiteSpace: 'pre-wrap', opacity: 0.85 }}>{st.available.notes}</pre>}
        </div>
      )}

      <div style={{ display: 'flex', gap: 10, flexWrap: 'wrap', alignItems: 'center', marginTop: 12 }}>
        <button className="btn" disabled={busy} onClick={() => { void run('Checked releases', () => api.otaCheck()) }}>
          Check for updates
        </button>
        <button
          className="btn"
          disabled={busy || printing}
          title={printing ? 'Disabled while printing or paused' : 'Switch U-Boot back to the previous rootfs slot and reboot'}
          onClick={() => {
            if (confirm('Switch back to the previous rootfs slot and reboot?')) {
              void run('Rollback initiated', () => api.otaRollback(true))
            }
          }}
        >
          Rollback slot
        </button>
        {cfg && (
          <>
            <label className={`switch ${cfg.enabled ? 'on' : ''}`}>
              <input type="checkbox" checked={cfg.enabled} disabled={busy} onChange={e => { void run(e.target.checked ? 'Auto-check enabled' : 'Auto-check disabled', () => api.otaConfig({ enabled: e.target.checked })) }} />
              <span className="track"><span className="knob" /></span>Auto-check
            </label>
            <label className={`switch ${cfg.auto_apply ? 'on' : ''}`}>
              <input type="checkbox" checked={cfg.auto_apply} disabled={busy} onChange={e => { void run(e.target.checked ? 'Auto-apply enabled' : 'Auto-apply disabled', () => api.otaConfig({ auto_apply: e.target.checked })) }} />
              <span className="track"><span className="knob" /></span>Auto-apply when idle
            </label>
          </>
        )}
      </div>
    </div>
  )
}
