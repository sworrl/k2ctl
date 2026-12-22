import { useEffect, useState } from 'react'
import { api, useStatus, type Profile, type Slot, type Box } from './api'
import CameraCard from './components/CameraCard'
import JobCard from './components/JobCard'
import TempsCard from './components/TempsCard'
import CfsCard from './components/CfsCard'
import ControlsCard from './components/ControlsCard'
import FansCard from './components/FansCard'
import SensorsCard from './components/SensorsCard'
import ModelCard from './components/ModelCard'
import Guard from './components/Guard'
import ChamberCard from './components/ChamberCard'
import LibraryCard from './components/LibraryCard'
import ShareCard from './components/ShareCard'
import OtaCard from './components/OtaCard'
import Backdrop from './components/Backdrop'
import { fxInfo, setFx, type Fx } from './tier'
import SlotDialog from './components/SlotDialog'
import StatusModal, { type StatusModalKind } from './components/StatusModal'
import { Spotlight, Toasts, Confetti, CardTilt } from './components/Fx'

function modelIconSrc(model?: string): string {
  const m = (model || '').toLowerCase()
  if (m.includes('plus') || m.includes('f008')) return '/models/k2-plus.png'
  if (m.includes('pro') || m.includes('f012')) return '/models/k2-pro.png'
  return '/models/k2.png'
}

export default function App() {
  const fx = fxInfo()
  const { status, live, error, wsUrl, lastUpdateMs, msgCount, reconnect } = useStatus()
  const [profiles, setProfiles] = useState<Profile[]>([])
  const [editing, setEditing] = useState<{ box: Box; slot: Slot } | null>(null)
  const [modal, setModal] = useState<StatusModalKind | null>(null)
  const [iconFallback, setIconFallback] = useState(false)

  useEffect(() => { api.profiles().then(setProfiles).catch(() => setProfiles([])) }, [])
  useEffect(() => { setIconFallback(false) }, [status?.printer.model])

  const p = status?.printer
  const jobState = status?.job.state || 'standby'
  const deviceOk = !!(status && (status.sources.cxws || status.sources.k2core))
  const online = !!(status && (status.sources.moonraker || deviceOk))

  return (
    <div className={`shell ${jobState}`}>
      {fx.tier !== 'basic' && <Backdrop active={jobState === 'printing'} lite={fx.tier === 'lite'} />}
      {fx.tier === 'full' && <><Spotlight /><CardTilt /></>}
      <Confetti fire={jobState === 'complete'} />
      <Toasts state={jobState} file={status?.job.file || ''} />
      <header className={`hero ${jobState}`}>
        <div className="hero-aurora" aria-hidden><i /><i /><i /></div>
        <div className="hero-inner">
          <img
            className="appicon"
            src={iconFallback ? '/favicon.png' : modelIconSrc(p?.model)}
            alt={p?.model || 'k2ctl'}
            onError={() => setIconFallback(true)}
          />
          <div className="who">
            <h1 className="shine">{p?.name || p?.hostname || 'K2'}</h1>
            <div className="sub">{p?.model || 'Creality K2'}{p?.klipper ? ` · Klipper ${p.klipper}` : ''}</div>
          </div>
          <button
            type="button"
            className="hero-state hero-btn"
            data-state={status ? (online ? jobState : 'offline') : 'nolink'}
            onClick={() => setModal('job')}
            title="View print and stage status"
          >
            <span className="word">{status ? (online ? jobState : 'offline') : 'no link'}</span>
            <span className="hero-meta">
              {jobState === 'printing' && status && !status.stage?.setup && <span className="hero-pct">{status.job.progress.toFixed(0)}<small>%</small></span>}
              {online && status?.stage && status.stage.group !== 'idle' && status.stage.group !== 'printing' &&
                <span className="hero-stage" data-group={status.stage.group} title={status.stage.detail || ''}>{status.stage.text}</span>}
              <span className="hero-cue">details</span>
            </span>
          </button>
          <div className="status-cluster" role="group" aria-label="Connection status">
            <button type="button" className={`status-chip ${status?.sources.moonraker ? 'ok' : 'bad'}`} onClick={() => setModal('moonraker')} title="Moonraker and Klipper diagnostics">
              <i className={`dot ${status?.sources.moonraker ? 'on' : ''}`} />
              <span>Moonraker</span>
            </button>
            <button type="button" className={`status-chip ${deviceOk ? 'ok' : 'bad'}`} onClick={() => setModal('device')} title="Device socket, k2core, and CFS status">
              <i className={`dot ${deviceOk ? 'on' : ''}`} />
              <span>Device</span>
            </button>
            <button type="button" className={`status-chip ${live ? 'ok' : 'bad'}`} onClick={() => setModal('live')} title="Live WebSocket feed and theme settings">
              <i className={`dot ${live ? 'on' : ''}`} />
              <span>Live</span>
            </button>
          </div>
        </div>
        <div className="hero-energy" aria-hidden />
      </header>

      {error && <div className="banner"><i className="spin" /> {status ? 'Lost the backend, retrying' : 'Waiting for the backend'}: {error}</div>}

      {status ? (
        <div className="grid">
          <Guard name="Camera" className="span-8"><CameraCard className="span-8" /></Guard>
          <div className="span-4" style={{ display: 'grid', gap: 14, alignContent: 'start' }}>
            <Guard name="Job"><JobCard status={status} /></Guard>
            <Guard name="Temperatures"><TempsCard status={status} /></Guard>
            <Guard name="Controls"><ControlsCard status={status} /></Guard>
          </div>
          <Guard name="Model" className="span-12"><ModelCard status={status} className="span-12" /></Guard>
          <Guard name="Chamber" className="span-6"><ChamberCard status={status} className="span-6" /></Guard>
          <Guard name="Fans" className="span-6"><FansCard status={status} className="span-6" /></Guard>
          <Guard name="CFS" className="span-12"><CfsCard status={status} className="span-12" onPick={(box, slot) => setEditing({ box, slot })} /></Guard>
          <Guard name="Library" className="span-12"><LibraryCard jobState={jobState} className="span-12" /></Guard>
          <Guard name="Share" className="span-12"><ShareCard className="span-12" /></Guard>
          <Guard name="Updates" className="span-12"><OtaCard className="span-12" jobState={jobState} /></Guard>
          {(status.errors ?? []).length > 0 && (
            <div className="card span-12"><h2>Device errors</h2><div className="errors">{(status.errors ?? []).map((e, i) => <div key={i}>{e}</div>)}</div></div>
          )}
          <Guard name="Sensors" className="span-12"><SensorsCard status={status} className="span-12" /></Guard>
        </div>
      ) : (
        <div className="grid"><Guard name="Camera" className="span-12"><CameraCard className="span-12" /></Guard></div>
      )}

      <div className="foot"><a href="https://falcontechnix.com" target="_blank" rel="noreferrer"><img src="/ft-logo.webp" alt="Falcon Technix" /></a><span>k2ctl</span><span>a Falcon Technix tool</span>
        <button type="button" className="btn small foot-theme" onClick={() => setModal('live')}>Theme &amp; Live</button>
        <label className="fx-pick" title={`auto picks ${fx.auto}: ${fx.reason}`}>effects
          <select value={fx.forced ? fx.tier : 'auto'} onChange={e => setFx(e.target.value as Fx | 'auto')}>
            <option value="auto">auto ({fx.auto})</option><option value="full">full</option><option value="lite">lite</option><option value="basic">basic</option>
          </select>
        </label>
      </div>

      {editing && status && (
        <SlotDialog box={editing.box} slot={editing.slot} profiles={profiles} printing={jobState === 'printing'}
          onClose={() => setEditing(null)} />
      )}
      {modal && (
        <StatusModal
          kind={modal}
          status={status}
          live={live}
          error={error}
          wsUrl={wsUrl}
          lastUpdateMs={lastUpdateMs}
          msgCount={msgCount}
          onReconnect={reconnect}
          onClose={() => setModal(null)}
        />
      )}
    </div>
  )
}
