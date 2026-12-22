import { useEffect, useRef, useState } from 'react'

export interface Temp { actual: number; target: number; max?: number }
export interface Slot {
  id: number; label: string; vendor: string; type: string; name: string; color: string; colors?: string[]; rfid: string
  min_temp: number; max_temp: number; pressure: number; percent: number; selected: boolean; state: number; editable: boolean
}
export interface Box { id: number; name: string; type: number; state: number; temp: number; humidity: number; serial?: string; slots: Slot[] }
export interface ChamberHeater { name: string; temp: number; target: number; power: number; max: number }
export interface Chamber { temp: number; min_seen: number; max_seen: number; fan_on: boolean; fan_speed: number; fan_target: number; fan_enabled: boolean; heater?: ChamberHeater }
export interface Status {
  printer: { hostname: string; name: string; model: string; state: string; raw_state: number; connected: boolean; klipper?: string; firmware?: string }
  temps: Record<string, Temp>
  chamber: Chamber
  job: { file: string; state: string; progress: number; layer: number; total_layers: number; time_left_s: number; elapsed_s: number; started_at?: number }
  cfs: { connected: boolean; enabled: boolean; boxes: Box[]; tool_map?: Record<string, string>; active?: string }
  light: boolean
  fans: Record<string, number>
  fan_on?: Record<string, boolean>
  fan_ctrl: FanCtrl
  speed_pct: number
  flow_pct: number
  position: string
  errors: string[]
  sources: Record<string, boolean>
  sensors: Record<string, Record<string, unknown>>
  device: Record<string, unknown>
  // what the printer is doing, worked out by k2ctl (internal/stage); missing on older backends
  stage?: Stage
  updated_at: string
}
export type StageGroup = 'offline' | 'klipper' | 'idle' | 'busy' | 'heating' | 'cooling' | 'setup' | 'printing' | 'pausing'
  | 'paused' | 'resuming' | 'cancelling' | 'cancelled' | 'complete' | 'error' | 'fault'
export interface Stage {
  key: string; group: StageGroup; text: string; detail?: string
  progress: number; step?: number; steps?: number; setup: boolean; source: string; since: string
  fault?: string; faults: number; hot: boolean; nozzle_c: number; light: boolean; light_off_s?: number
  prompt?: string; prompt_wait?: boolean
}
export interface MotionSample { t: number; at: string; x: number; y: number; z: number; v: number }
export interface GFile { path: string; size: number; modified: number }
export interface Sample { t: number; v: Record<string, [number, number]> }
export interface TempsHistory { step_s: number; samples: Sample[] }
export interface Fan { on: boolean; pct: number }
export interface FanRec { part: number; aux: number; chamber: number; source: string }
export interface FanCtrl { part: Fan; aux: Fan; chamber: Fan; recommended: FanRec }
export type FanKey = 'part' | 'aux' | 'chamber'
export interface Profile {
  id: string; vendor: string; name: string; type: string; min_temp: number; max_temp: number; pressure: number
  rfid?: string; color?: string; colors?: string[]; density?: number; notes?: string; slicer_preset?: string
  cfs?: { ok: boolean; reason?: string }; warnings?: string[]; dry?: { temp_c: number; hours: number }
}

export interface JobMaterial { type: string; name?: string; color?: string; density: number; mm: number; g: number; gcode_price_kg?: number; price_kg: number; cost: number; source: string }
export interface Job {
  id: string; file: string; title: string; status: string; start: number; end?: number; total_s: number; print_s: number
  filament_mm: number; bed_c: number; nozzle_c: number; slicer_s?: number; height_mm?: number; thumb: boolean; exists: boolean
  materials: JobMaterial[]; meter: { secs: number; bed_duty_s: number; hot_duty_s: number }
  g: number; kwh: number; filament_cost: number; energy_cost: number; cost: number; measured_pct: number
}
export interface CostSettings {
  currency: string; kwh_price: number; hotend_w: number; bed_w: number; base_w: number; ambient_c: number; default_kg: number
  price_per_kg: Record<string, number>
}
export interface JobTotals { jobs: number; g: number; kwh: number; filament_cost: number; energy_cost: number; cost: number; hours: number }
export interface JobLedger { settings: CostSettings; totals: JobTotals; jobs: Job[] }

/** Error thrown by request(); carries the HTTP status and the JSON body (e.g. cfs_incompatible). */
export class ApiError extends Error {
  status: number; body: Record<string, unknown>
  constructor(status: number, body: Record<string, unknown>, msg: string) { super(msg); this.status = status; this.body = body }
}

/** Flexible filament cannot be fed by the CFS (Creality: it bends in the tubes). */
export function flexible(type?: string, name?: string): boolean { return /TPU|TPE|FLEX/i.test(`${type ?? ''} ${name ?? ''}`) }

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const r = await fetch(path, { headers: { 'Content-Type': 'application/json' }, ...init })
  const body = await r.json().catch(() => ({}))
  if (!r.ok) throw new ApiError(r.status, body, body.error || r.statusText)
  return body as T
}

export type OtaPhase = 'idle' | 'checking' | 'available' | 'downloading' | 'verifying' | 'applying' | 'pending_reboot' | 'error'
export interface OtaManifest {
  version: string; img_url: string; sha256: string; notes: string
  min_version?: string; published_at?: string; size_bytes?: number
}
export interface OtaPending {
  from_slot: 'a' | 'b'; to_slot: 'a' | 'b'; previous_version: string; target_version: string; attempts: number; created_at: string
}
export interface OtaStatus {
  current_version: string; active_slot?: 'a' | 'b' | null; phase: OtaPhase
  available?: OtaManifest | null; pending_verification?: OtaPending | null
  last_check?: string | null; download_progress?: number | null; last_error?: string | null
}
export interface OtaConfig {
  enabled: boolean; check_interval_hours: number; manifest_url: string; auto_apply: boolean; channel: string
}

export const api = {
  status: () => request<Status>('/api/status'),
  profiles: () => request<Profile[]>('/api/profiles'),
  tempsHistory: () => request<TempsHistory>('/api/temps/history'),
  files: () => request<GFile[]>('/api/files'),
  motion: () => request<{ now: string; samples: MotionSample[] }>('/api/motion'),
  /** fan_threshold: exhaust fan runs above this (M141); heat: heater_generic setpoint when fitted */
  setChamber: (body: { fan_threshold?: number; heat?: number }) =>
    request<{ ok: boolean; sent: string[] }>('/api/chamber', { method: 'POST', body: JSON.stringify(body) }),
  setMaterial: (box: number, slot: number, body: Record<string, unknown>) =>
    request<{ ok: boolean }>(`/api/cfs/${box}/${slot}/material`, { method: 'POST', body: JSON.stringify(body) }),
  print: (action: 'pause' | 'resume' | 'cancel') =>
    request<{ ok: boolean }>(`/api/print/${action}`, { method: 'POST', body: JSON.stringify({ confirm: action === 'cancel' }) }),
  light: (on: boolean) => request<{ ok: boolean }>('/api/light', { method: 'POST', body: JSON.stringify({ on }) }),
  fans: () => request<FanCtrl>('/api/fans'),
  /** body: {part|aux|chamber: percent} and/or {part_on|aux_on|chamber_on: bool} */
  setFans: (body: Partial<Record<FanKey, number>> & Partial<Record<`${FanKey}_on`, boolean>>) =>
    request<FanCtrl>('/api/fans', { method: 'POST', body: JSON.stringify(body) }),
  fansRecommended: (profile?: string) =>
    request<{ ok: boolean; applied: FanRec; fans: FanCtrl }>('/api/fans/recommended', { method: 'POST', body: JSON.stringify(profile ? { profile } : {}) }),
  jobs: () => request<JobLedger>('/api/jobs'),
  setCostSettings: (body: Partial<CostSettings>) =>
    request<CostSettings>('/api/costs/settings', { method: 'POST', body: JSON.stringify(body) }),
  gcode: (script: string) => request<{ ok: boolean }>('/api/gcode', { method: 'POST', body: JSON.stringify({ script }) }),
  // share my print status (docs/share.md)
  share: () => request<ShareState>('/api/share'),
  setShare: (body: Partial<Pick<ShareState, 'enabled' | 'include_camera' | 'include_lapse' | 'include_model' | 'status_interval_s' | 'camera_interval_s'>>) =>
    request<ShareState>('/api/share', { method: 'POST', body: JSON.stringify(body) }),
  shareLink: (link: string) => request<ShareState>('/api/share/link', { method: 'POST', body: JSON.stringify({ link }) }),
  shareUnlink: () => request<ShareState>('/api/share/link', { method: 'DELETE' }),
  shareTest: () => request<{ ok: boolean; share: ShareState }>('/api/share/test', { method: 'POST', body: '{}' }),
  otaStatus: () => request<{ status: OtaStatus; config: OtaConfig }>('/api/ota/status'),
  otaCheck: () => request<{ available: OtaManifest | null; status: OtaStatus }>('/api/ota/check', { method: 'POST', body: '{}' }),
  otaApply: (confirm: boolean, path?: string) =>
    request<{ ok: boolean }>('/api/ota/apply', { method: 'POST', body: JSON.stringify({ confirm, ...(path ? { path } : {}) }) }),
  otaRollback: (confirm: boolean) =>
    request<{ ok: boolean }>('/api/ota/rollback', { method: 'POST', body: JSON.stringify({ confirm }) }),
  otaConfig: (patch: Partial<OtaConfig>) =>
    request<OtaConfig>('/api/ota/config', { method: 'POST', body: JSON.stringify(patch) }),
  heal: () => request<Record<string, unknown>>('/api/heal'),
  version: () => request<{ version: string; firmware_guard?: Record<string, unknown> }>('/api/version'),
}

/** GET /api/share: the publisher's settings (never the key) and its state. */
export type ShareState = {
  enabled: boolean; relay_host: string; channel_id: string; has_key: boolean; pubkey: string
  include_camera: boolean; include_lapse: boolean; include_model: boolean
  status_interval_s: number; camera_interval_s: number
  running: boolean; transport: string; last_publish: string; last_ack: string; last_error: string
  seq: number; lost: number; job: number
  sent: { status: number; camera: number; lapse: number; path: number }
}

/** Live status over the backend WebSocket, with polling as a fallback. */
export function useStatus(): {
  status: Status | null
  live: boolean
  error: string | null
  wsUrl: string
  lastUpdateMs: number | null
  msgCount: number
  reconnect: () => void
} {
  const [status, setStatus] = useState<Status | null>(null)
  const [live, setLive] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [lastUpdateMs, setLastUpdateMs] = useState<number | null>(null)
  const [msgCount, setMsgCount] = useState(0)
  const wsRef = useRef<WebSocket | null>(null)
  const reconnectRef = useRef<(() => void) | null>(null)
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  const wsUrl = `${proto}://${location.host}/api/ws`

  useEffect(() => {
    let closed = false
    let retry = 1000
    let pollTimer: number | undefined
    let retryTimer: number | undefined

    const poll = async () => {
      try {
        setStatus(await api.status())
        setLastUpdateMs(Date.now())
        setError(null)
      } catch (e) {
        setError((e as Error).message)
      }
    }

    const connect = () => {
      if (closed) return
      if (retryTimer) { clearTimeout(retryTimer); retryTimer = undefined }
      const ws = new WebSocket(wsUrl)
      wsRef.current = ws
      ws.onopen = () => {
        setLive(true)
        setError(null)
        retry = 1000
        if (pollTimer) { clearInterval(pollTimer); pollTimer = undefined }
      }
      ws.onmessage = (ev) => {
        try {
          setStatus(JSON.parse(ev.data))
          setLastUpdateMs(Date.now())
          setMsgCount(c => c + 1)
        } catch { /* ignore */ }
      }
      ws.onclose = () => {
        setLive(false)
        if (closed) return
        if (!pollTimer) { void poll(); pollTimer = window.setInterval(poll, 3000) }
        retryTimer = window.setTimeout(connect, retry)
        retry = Math.min(retry * 2, 15000)
      }
      ws.onerror = () => ws.close()
    }

    reconnectRef.current = () => {
      if (closed) return
      retry = 1000
      if (retryTimer) { clearTimeout(retryTimer); retryTimer = undefined }
      if (wsRef.current) {
        try { wsRef.current.close() } catch { /* ignore */ }
      } else {
        connect()
      }
    }

    void poll()
    connect()
    return () => {
      closed = true
      reconnectRef.current = null
      wsRef.current?.close()
      if (pollTimer) clearInterval(pollTimer)
      if (retryTimer) clearTimeout(retryTimer)
    }
  }, [wsUrl])

  const reconnect = () => reconnectRef.current?.()
  return { status, live, error, wsUrl, lastUpdateMs, msgCount, reconnect }
}

/** CSS background for a single color or a multi-color (rainbow) spool. */
export function swatchStyle(colors?: string[] | null, single?: string): string {
  const cs = (colors && colors.length ? colors : single ? [single] : []).filter(Boolean)
  if (cs.length === 0) return 'transparent'
  if (cs.length === 1) return cs[0]
  return `linear-gradient(90deg, ${cs.join(', ')})`
}

export function fmtDuration(s: number): string {
  if (!s || s < 0) return '-'
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60)
  return h ? `${h}h ${m.toString().padStart(2, '0')}m` : `${m}m ${Math.floor(s % 60).toString().padStart(2, '0')}s`
}

/** 24-hour clock HH:MM for a Date, unix seconds, or seconds from now. */
export function fmtClock(when: number | Date, fromNow = false): string {
  let d: Date
  if (when instanceof Date) d = when
  else if (fromNow) { if (!when || when < 0) return '-'; d = new Date(Date.now() + when * 1000) }
  else { if (!when) return '-'; d = new Date(when * 1000) }
  return `${d.getHours().toString().padStart(2, '0')}:${d.getMinutes().toString().padStart(2, '0')}`
}

/** Duration in a fixed h:mm:ss form so the digits do not jump around. */
export function fmtHMS(s: number): string {
  if (!s || s < 0) return '-'
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = Math.floor(s % 60)
  return `${h}:${m.toString().padStart(2, '0')}:${sec.toString().padStart(2, '0')}`
}

export function baseName(p: string): string {
  return p ? p.split('/').pop() || p : ''
}
