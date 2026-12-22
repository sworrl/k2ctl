import { useEffect, useState } from 'react'
import { api, baseName, fmtClock, fmtDuration, fmtHMS, type Status } from '../api'
import { fxInfo, setFx, type Fx } from '../tier'

export type StatusModalKind = 'job' | 'moonraker' | 'device' | 'live'

export type ThemeId = 'cyan' | 'amber' | 'emerald' | 'crimson'

const THEMES: { id: ThemeId; label: string; color: string; desc: string }[] = [
  { id: 'cyan', label: 'Cyan Telemetry', color: '#22d3ee', desc: 'Default cold-blue K2 house palette' },
  { id: 'amber', label: 'Foundry Amber', color: '#f59e0b', desc: 'Warm industrial readout glow' },
  { id: 'emerald', label: 'Matrix Emerald', color: '#34d399', desc: 'High-contrast workshop green' },
  { id: 'crimson', label: 'Redline Crimson', color: '#fb7185', desc: 'Night-shift low-glare red' },
]

function applyTheme(id: ThemeId) {
  document.documentElement.dataset.theme = id
  try { localStorage.setItem('k2ctl.theme', id) } catch { /* ignore */ }
}

function getTheme(): ThemeId {
  const cur = document.documentElement.dataset.theme
  if (cur === 'amber' || cur === 'emerald' || cur === 'crimson' || cur === 'cyan') return cur
  return 'cyan'
}

export default function StatusModal({
  kind,
  status,
  live,
  error,
  wsUrl,
  lastUpdateMs,
  msgCount,
  onReconnect,
  onClose,
}: {
  kind: StatusModalKind
  status: Status | null
  live: boolean
  error: string | null
  wsUrl: string
  lastUpdateMs: number | null
  msgCount: number
  onReconnect: () => void
  onClose: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState<string | null>(null)
  const [nowMs, setNowMs] = useState(() => Date.now())
  const [verInfo, setVerInfo] = useState<{ version: string; firmware_guard?: Record<string, unknown> } | null>(null)
  const [healInfo, setHealInfo] = useState<Record<string, unknown> | null>(null)
  const [theme, setTheme] = useState<ThemeId>(() => getTheme())
  const fx = fxInfo()

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  useEffect(() => {
    if (kind !== 'live') return
    const id = window.setInterval(() => setNowMs(Date.now()), 500)
    return () => clearInterval(id)
  }, [kind])

  useEffect(() => {
    if (kind !== 'moonraker' && kind !== 'device') return
    let active = true
    api.version().then(v => { if (active) setVerInfo(v) }).catch(() => {})
    api.heal().then(h => { if (active) setHealInfo(h) }).catch(() => {})
    return () => { active = false }
  }, [kind])

  const act = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true); setNote(null)
    try {
      await fn()
      setNote(`${label} sent.`)
    } catch (e) {
      setNote((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const job = status?.job
  const jobState = job?.state || 'standby'
  const stage = status?.stage
  const moonOk = !!status?.sources.moonraker
  const klipperOk = !!status?.sources.klipper
  const devOk = !!(status?.sources.cxws || status?.sources.k2core)

  const ageText = lastUpdateMs
    ? `${Math.max(0, (nowMs - lastUpdateMs) / 1000).toFixed(1)}s ago`
    : 'none yet'

  let title = 'Status'
  let subtitle = ''
  let pillClass = 'standby'
  let pillText = 'IDLE'

  if (kind === 'job') {
    title = 'Print & Stage Status'
    subtitle = job?.file ? baseName(job.file) : 'No active file loaded'
    pillClass = jobState === 'printing' ? 'printing'
      : jobState === 'paused' ? 'paused'
      : jobState === 'complete' ? 'complete'
      : jobState === 'error' ? 'error'
      : 'standby'
    pillText = jobState.toUpperCase()
  } else if (kind === 'moonraker') {
    title = 'Moonraker & Klipper'
    subtitle = 'Motion host, heaters, and firmware guard'
    pillClass = moonOk && klipperOk ? 'connected' : moonOk ? 'paused' : 'error'
    pillText = moonOk ? (klipperOk ? 'READY' : (status?.printer.klipper || 'DEGRADED').toUpperCase()) : 'OFFLINE'
  } else if (kind === 'device') {
    title = 'Device & k2core'
    subtitle = 'CFS boxes, chamber light, and fault monitor'
    pillClass = devOk ? ((stage?.faults ?? 0) > 0 ? 'paused' : 'connected') : 'error'
    pillText = devOk ? ((stage?.faults ?? 0) > 0 ? `${stage?.faults} FAULT${stage?.faults === 1 ? '' : 'S'}` : 'CONNECTED') : 'OFFLINE'
  } else {
    title = 'Live Telemetry & Theme'
    subtitle = 'WebSocket feed, effects tier, and palette'
    pillClass = live ? 'connected' : 'error'
    pillText = live ? 'LIVE WS' : 'POLLING'
  }

  const nozzle = status?.temps.nozzle
  const bed = status?.temps.bed
  const chamber = status?.chamber
  const fwGuard = (healInfo || verInfo?.firmware_guard) as Record<string, unknown> | undefined
  const fwGuardEntries = fwGuard ? Object.entries(fwGuard).slice(0, 6) : []

  const totalLoadedSlots = (status?.cfs.boxes ?? []).reduce(
    (acc, b) => acc + b.slots.filter(s => s.state !== 0).length,
    0,
  )

  return (
    <div className="modal-bg" onClick={onClose}>
      <div className="modal status-modal" role="dialog" aria-modal="true" aria-label={title} onClick={e => e.stopPropagation()}>
        <header>
          <div className="smodal-head">
            <h3>{title}</h3>
            <span className="smodal-sub">{subtitle}</span>
          </div>
          <div className="smodal-head-right">
            <span className={`pill ${pillClass}`}><i className={`dot ${pillClass === 'connected' || pillClass === 'printing' || pillClass === 'complete' ? 'on' : ''}`} />{pillText}</span>
            <button type="button" className="btn small" onClick={onClose}>Close</button>
          </div>
        </header>

        <div className="body">
          {kind === 'job' && (
            <>
              <div className="sbar">
                <div className="sbar-top">
                  <span>{stage?.text || jobState}</span>
                  <b className="tnum">{(job?.progress ?? 0).toFixed(1)}%</b>
                </div>
                <div className="bar spectrum"><i style={{ width: `${Math.min(100, Math.max(0, job?.progress ?? 0))}%` }} /></div>
              </div>
              <div className="sgrid">
                <dl className="skv">
                  <dt>File</dt><dd>{job?.file ? baseName(job.file) : 'none'}</dd>
                  <dt>Stage</dt><dd>{stage ? `${stage.group} (${stage.text})` : 'none'}</dd>
                  <dt>Detail</dt><dd>{stage?.detail || 'none'}</dd>
                  <dt>Layer</dt><dd className="tnum">{job && job.total_layers > 0 ? `${job.layer} / ${job.total_layers}` : (job?.layer ?? 0)}</dd>
                  <dt>Elapsed</dt><dd className="tnum">{fmtHMS(job?.elapsed_s ?? 0)}</dd>
                  <dt>Remaining</dt><dd className="tnum">{job && job.time_left_s > 0 ? fmtDuration(job.time_left_s) : '-'}</dd>
                  <dt>ETA</dt><dd className="tnum">{job && job.time_left_s > 0 ? fmtClock(job.time_left_s, true) : '-'}</dd>
                </dl>
                <dl className="skv">
                  <dt>Nozzle</dt><dd className="tnum">{nozzle ? `${nozzle.actual.toFixed(1)} / ${nozzle.target.toFixed(0)} C` : '-'}</dd>
                  <dt>Bed</dt><dd className="tnum">{bed ? `${bed.actual.toFixed(1)} / ${bed.target.toFixed(0)} C` : '-'}</dd>
                  <dt>Chamber</dt><dd className="tnum">{chamber ? `${chamber.temp.toFixed(1)} C` : '-'}</dd>
                  <dt>Speed / Flow</dt><dd className="tnum">{status ? `${status.speed_pct}% / ${status.flow_pct}%` : '-'}</dd>
                  <dt>Position</dt><dd className="tnum">{status?.position || '-'}</dd>
                  <dt>Chamber light</dt><dd>{status?.light ? 'On' : 'Off'}{stage?.light_off_s && stage.light_off_s > 0 ? ` (off in ${fmtDuration(stage.light_off_s)})` : ''}</dd>
                  <dt>Stage since</dt><dd className="tnum">{stage?.since ? new Date(stage.since).toLocaleTimeString() : '-'}</dd>
                </dl>
              </div>
              {(status?.errors ?? []).length > 0 && (
                <div className="sbox err">
                  <div className="sbox-title">Active Errors</div>
                  {(status?.errors ?? []).map((e, i) => <div key={i} className="mono">{e}</div>)}
                </div>
              )}
              <div className="status-actions">
                {jobState === 'printing' && (
                  <button type="button" className="btn" disabled={busy} onClick={() => act('Pause', () => api.print('pause'))}>Pause print</button>
                )}
                {jobState === 'paused' && (
                  <button type="button" className="btn primary" disabled={busy} onClick={() => act('Resume', () => api.print('resume'))}>Resume print</button>
                )}
                <button type="button" className="btn" disabled={busy || !status} onClick={() => act(status?.light ? 'Light off' : 'Light on', () => api.light(!status?.light))}>
                  Light {status?.light ? 'Off' : 'On'}
                </button>
              </div>
            </>
          )}

          {kind === 'moonraker' && (
            <>
              <div className="sgrid">
                <dl className="skv">
                  <dt>Moonraker</dt><dd>{moonOk ? 'Connected' : 'Disconnected'}</dd>
                  <dt>Klipper state</dt><dd>{status?.printer.klipper || 'unknown'}</dd>
                  <dt>Printer model</dt><dd>{status?.printer.model || 'Creality K2'}</dd>
                  <dt>k2ctl version</dt><dd className="tnum">{verInfo?.version || status?.printer.firmware || 'unknown'}</dd>
                  <dt>Updated</dt><dd className="tnum">{status?.updated_at ? new Date(status.updated_at).toLocaleTimeString() : '-'}</dd>
                </dl>
                <dl className="skv">
                  <dt>Nozzle</dt><dd className="tnum">{nozzle ? `${nozzle.actual.toFixed(1)} / ${nozzle.target.toFixed(0)} C` : '-'}</dd>
                  <dt>Bed</dt><dd className="tnum">{bed ? `${bed.actual.toFixed(1)} / ${bed.target.toFixed(0)} C` : '-'}</dd>
                  <dt>Chamber</dt><dd className="tnum">{chamber ? `${chamber.temp.toFixed(1)} C` : '-'}</dd>
                  <dt>Part / Aux / Case</dt><dd className="tnum">{status ? `${status.fan_ctrl.part.pct}% / ${status.fan_ctrl.aux.pct}% / ${status.fan_ctrl.chamber.pct}%` : '-'}</dd>
                  <dt>Webhook msg</dt><dd>{stage?.fault || 'none'}</dd>
                </dl>
              </div>
              {fwGuardEntries.length > 0 && (
                <div className="sbox">
                  <div className="sbox-title">Firmware Guard</div>
                  <dl className="skv">
                    {fwGuardEntries.map(([k, v]) => (
                      <div className="skv-pair" key={k}>
                        <dt>{k}</dt>
                        <dd className="mono">{typeof v === 'object' ? JSON.stringify(v) : String(v)}</dd>
                      </div>
                    ))}
                  </dl>
                </div>
              )}
              {(status?.errors ?? []).length > 0 && (
                <div className="sbox err">
                  <div className="sbox-title">Printer Errors</div>
                  {(status?.errors ?? []).map((e, i) => <div key={i} className="mono">{e}</div>)}
                </div>
              )}
              <div className="status-actions">
                <button type="button" className="btn" disabled={busy} onClick={() => act('Refresh status', () => api.status())}>Refresh status</button>
              </div>
            </>
          )}

          {kind === 'device' && (
            <>
              <div className="sgrid">
                <dl className="skv">
                  <dt>k2core link</dt><dd>{status?.sources.k2core ? 'Online' : 'Offline'}</dd>
                  <dt>Device socket</dt><dd>{devOk ? 'Online (cxws)' : 'Offline'}</dd>
                  <dt>CFS connected</dt><dd>{status?.cfs.connected ? `Yes (${status.cfs.boxes.length} box${status.cfs.boxes.length === 1 ? '' : 'es'})` : 'No'}</dd>
                  <dt>Loaded spools</dt><dd className="tnum">{totalLoadedSlots}</dd>
                  <dt>Active slot</dt><dd className="tnum">{status?.cfs.active || 'none'}</dd>
                </dl>
                <dl className="skv">
                  <dt>Chamber light</dt><dd>{status?.light ? 'On' : 'Off'}</dd>
                  <dt>Auto-off timer</dt><dd className="tnum">{stage?.light_off_s != null && stage.light_off_s > 0 ? fmtDuration(stage.light_off_s) : 'not counting'}</dd>
                  <dt>Unacked faults</dt><dd className="tnum">{stage?.faults ?? 0}</dd>
                  <dt>Fault message</dt><dd>{stage?.fault || 'none'}</dd>
                  <dt>k2ctl version</dt><dd className="tnum">{verInfo?.version || status?.printer.firmware || 'unknown'}</dd>
                </dl>
              </div>
              {(status?.cfs.boxes ?? []).length > 0 && (
                <div className="sbox">
                  <div className="sbox-title">CFS & External Bays</div>
                  <div className="sbox-list">
                    {status?.cfs.boxes.map(b => (
                      <div key={b.id} className="sbox-row">
                        <b>{b.name || `Box ${b.id}`}</b>
                        <span className="mono">{b.slots.filter(s => s.state !== 0).length}/{b.slots.length} loaded</span>
                        <span className="mono">{b.type === 0 ? `${b.temp.toFixed(1)} C · ${b.humidity.toFixed(0)}% RH` : 'external holder'}</span>
                      </div>
                    ))}
                  </div>
                </div>
              )}
              <div className="status-actions">
                <button type="button" className="btn" disabled={busy || !status} onClick={() => act(status?.light ? 'Light off' : 'Light on', () => api.light(!status?.light))}>
                  Light {status?.light ? 'Off' : 'On'}
                </button>
              </div>
            </>
          )}

          {kind === 'live' && (
            <>
              <div className="sgrid">
                <dl className="skv">
                  <dt>Transport</dt><dd>{live ? 'WebSocket (live push)' : 'HTTP polling fallback (3s)'}</dd>
                  <dt>Endpoint</dt><dd className="mono wrap">{wsUrl}</dd>
                  <dt>Last update</dt><dd className="tnum">{ageText}</dd>
                  <dt>WS messages</dt><dd className="tnum">{msgCount}</dd>
                </dl>
                <dl className="skv">
                  <dt>Backend error</dt><dd>{error || 'none'}</dd>
                  <dt>Current theme</dt><dd>{THEMES.find(t => t.id === theme)?.label || theme}</dd>
                  <dt>Effects tier</dt><dd>{fx.forced ? fx.tier : `auto (${fx.auto})`}</dd>
                  <dt>Tier reason</dt><dd>{fx.reason}</dd>
                </dl>
              </div>

              <div className="sbox">
                <div className="sbox-title">Accent Theme</div>
                <div className="theme-swatches">
                  {THEMES.map(t => (
                    <button
                      key={t.id}
                      type="button"
                      className={`theme-btn ${theme === t.id ? 'sel' : ''}`}
                      onClick={() => { applyTheme(t.id); setTheme(t.id) }}
                    >
                      <i style={{ background: t.color, boxShadow: `0 0 10px ${t.color}` }} />
                      <div>
                        <b>{t.label}</b>
                        <small>{t.desc}</small>
                      </div>
                    </button>
                  ))}
                </div>
              </div>

              <div className="sbox">
                <div className="sbox-title">Effects Tier</div>
                <div className="fx-buttons">
                  {(['auto', 'full', 'lite', 'basic'] as const).map(opt => {
                    const active = opt === 'auto' ? !fx.forced : (fx.forced && fx.tier === opt)
                    return (
                      <button
                        key={opt}
                        type="button"
                        className={`btn small ${active ? 'primary' : ''}`}
                        onClick={() => setFx(opt as Fx | 'auto')}
                      >
                        {opt === 'auto' ? `Auto (${fx.auto})` : opt}
                      </button>
                    )
                  })}
                </div>
              </div>

              <div className="status-actions">
                <button type="button" className="btn primary" onClick={() => { onReconnect(); setNote('Reconnecting WebSocket...') }}>
                  Reconnect now
                </button>
              </div>
            </>
          )}
        </div>

        <footer>
          {note && <span className={`msg ${note.endsWith('sent.') || note.startsWith('Reconnecting') ? '' : 'err'}`}>{note}</span>}
          <span className="smodal-hint">Press Esc or click outside to close</span>
        </footer>
      </div>
    </div>
  )
}
