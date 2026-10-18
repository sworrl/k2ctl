// k2share widget: finds every <div data-k2share="https://relay/c/c_..."> and shows
// the channel's print: the model growing as a wireframe, the camera still, the
// timelapse so far, progress and time left. Everything it loads comes from the
// origin of that URL and nowhere else; three.js is bundled in (see widget.go).
//
// Attributes: data-view="model|camera|lapse|auto" (auto cycles every 12 s),
// data-key (private channel), data-key-from-hash (read #k= from the page URL, used
// by the relay's own /widget/{id} page), data-pubkey (the printer's Ed25519 key:
// every status and blob is verified and a "verified" mark shown, with the k2ctl icon
// from the relay's /k2ctl-icon.png beside it), data-theme="light",
// data-debug (shows lost packets and the link state).

import {
  WebGLRenderer, Scene, PerspectiveCamera, BufferGeometry, BufferAttribute,
  LineSegments, LineBasicMaterial, Color, Vector3, AdditiveBlending,
} from 'three';
import { decodePath, layerStart } from './decode.js';
import { verify } from './ed25519.js';

const VERSION = '1';
const BED = 260; // mm, the K2 bed; the grid is drawn 262 wide with a 1 mm margin
const CYCLE_MS = 12000;
const CAMERA_POLL_MS = 15000;
const STATUS_POLL_MS = 5000;
const LAPSE_FPS = 6;
const LAPSE_HOLD_MS = 1500;
const LAPSE_KEEP = 300; // frames kept in memory; more are sampled down

const CSS = `
.k2s{position:relative;display:block;box-sizing:border-box;width:100%;height:100%;min-height:160px;overflow:hidden;border-radius:12px;
 background:var(--bg);color:var(--text);font:13px/1.3 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;cursor:pointer;user-select:none;-webkit-tap-highlight-color:transparent;
 --bg:#05070d;--panel:#0b1018;--panel-fade:rgba(11,16,24,0);--text:#e6edf5;--muted:#8fa4ba;--accent:#22d3ee;--ok:#34d399;--warn:#fbbf24;--bad:#f87171;--ring:rgba(143,164,186,.25)}
.k2s[data-theme=light]{--bg:#eef2f7;--panel:#ffffff;--panel-fade:rgba(255,255,255,0);--text:#0b1018;--muted:#51637a;--ring:rgba(81,99,122,.25)}
.k2s *{box-sizing:border-box}
.k2s-stage{position:absolute;inset:0;background:var(--bg);transition:filter .6s,opacity .6s}
.k2s-stage canvas,.k2s-stage img{position:absolute;inset:0;width:100%;height:100%;display:block}
.k2s-stage img{object-fit:contain;background:#000}
.k2s-dim .k2s-stage{filter:grayscale(.7);opacity:.45}
.k2s-hide{display:none!important}
.k2s-head{position:absolute;left:0;right:0;top:0;display:flex;align-items:center;gap:10px;padding:8px 10px;
 background:linear-gradient(var(--panel) 0%,var(--panel-fade) 100%);pointer-events:none}
.k2s-ring{flex:none;width:40px;height:40px}
.k2s-ring circle{fill:none;stroke-width:3.5}
.k2s-ring .k2s-track{stroke:var(--ring)}
.k2s-ring .k2s-arc{stroke:var(--accent);stroke-linecap:round;transform:rotate(-90deg);transform-origin:50% 50%;transition:stroke-dashoffset .8s}
.k2s-ring text{fill:var(--text);font-size:11px;font-weight:600;text-anchor:middle;dominant-baseline:central}
.k2s-info{flex:1 1 auto;min-width:0}
.k2s-l1{font-weight:600;font-size:13px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.k2s-l2{color:var(--muted);font-size:12px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.k2s-right{flex:none;display:flex;align-items:center;gap:6px}
.k2s-pill{font-size:11px;font-weight:600;letter-spacing:.02em;text-transform:uppercase;padding:3px 8px;border-radius:999px;background:var(--panel);border:1px solid var(--ring);color:var(--muted)}
.k2s-pill[data-s=printing]{color:var(--accent);border-color:var(--accent)}
.k2s-pill[data-s=paused]{color:var(--warn);border-color:var(--warn)}
.k2s-pill[data-s=complete]{color:var(--ok);border-color:var(--ok)}
.k2s-pill[data-s=error],.k2s-pill[data-s=cancelled],.k2s-pill[data-s=lost]{color:var(--bad);border-color:var(--bad)}
.k2s-sw{display:flex;gap:3px}
.k2s-sw i{display:block;width:12px;height:12px;border-radius:50%;border:1px solid rgba(255,255,255,.35);box-shadow:0 0 0 1px rgba(0,0,0,.4)}
.k2s-mark{font-size:11px;color:var(--muted);white-space:nowrap}
.k2s-mark[data-v=ok]{color:var(--ok)}
.k2s-mark[data-v=bad]{color:var(--bad)}
.k2s-badge{flex:none;width:18px;height:18px;display:block;filter:drop-shadow(0 0 3px rgba(34,211,238,.35))}
.k2s-foot{position:absolute;left:0;right:0;bottom:0;display:flex;align-items:center;gap:8px;padding:6px 10px;font-size:11px;color:var(--muted);
 background:linear-gradient(var(--panel-fade) 0%,var(--panel) 100%);pointer-events:none}
.k2s-tabs{display:flex;gap:10px}
.k2s-tabs span{opacity:.55}
.k2s-tabs span.k2s-on{opacity:1;color:var(--accent);font-weight:600}
.k2s-live{display:inline-block;width:7px;height:7px;border-radius:50%;background:var(--ok);box-shadow:0 0 6px var(--ok);margin-right:4px;vertical-align:middle;transition:opacity 1s}
.k2s-live.k2s-old{opacity:.2;box-shadow:none}
.k2s-note{flex:1;text-align:right;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.k2s-msg{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;text-align:center;padding:48px 16px;color:var(--muted);font-size:13px;pointer-events:none}
.k2s-msg b{color:var(--text);font-weight:600}
@media (max-width:360px){.k2s-ring{width:34px;height:34px}.k2s-l1{font-size:12px}.k2s-l2{font-size:11px}.k2s-mark,.k2s-badge{display:none}.k2s-head{gap:8px;padding:6px 8px}}
`;

const reducedMotion = typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches;
const td = new TextDecoder();

function b64d(s) {
  if (!s) return null;
  s = s.replace(/-/g, '+').replace(/_/g, '/');
  while (s.length % 4) s += '=';
  const bin = atob(s);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function el(tag, cls, parent) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (parent) parent.appendChild(e);
  return e;
}

function fmtLeft(s) {
  if (!(s > 0)) return '';
  if (s < 60) return '< 1 min left';
  const h = Math.floor(s / 3600), m = Math.round((s % 3600) / 60);
  return (h ? h + ' h ' : '') + m + ' min left';
}

function fmtAgo(iso, now) {
  const t = Date.parse(iso);
  if (!t) return '';
  const s = Math.max(0, Math.round((now - t) / 1000));
  if (s < 90) return s + ' s ago';
  if (s < 5400) return Math.round(s / 60) + ' min ago';
  return Math.round(s / 3600) + ' h ago';
}

function fmtClock(iso) {
  const t = new Date(iso);
  return isNaN(t) ? '' : t.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

/** Binary helpers for the signed-bytes checks. */
function startsWith(u8, s) {
  for (let i = 0; i < s.length; i++) if (u8[i] !== s.charCodeAt(i)) return false;
  return true;
}
function sameBytes(a, aOff, b) {
  for (let i = 0; i < b.length; i++) if (a[aOff + i] !== b[i]) return false;
  return true;
}

class Widget {
  constructor(host) {
    this.host = host;
    const src = host.getAttribute('data-k2share');
    this.base = new URL(src, location.href);
    this.origin = this.base.origin;
    this.path = this.base.pathname.replace(/\/+$/, '');
    this.id = this.path.split('/').pop();
    this.channel = b64d(this.id.replace(/^c_/, ''));
    this.key = host.getAttribute('data-key') || '';
    if (!this.key && host.hasAttribute('data-key-from-hash')) {
      const m = /(?:^|[#&])k=([^&]+)/.exec(location.hash);
      if (m) this.key = decodeURIComponent(m[1]);
    }
    this.pubkey = b64d(host.getAttribute('data-pubkey') || '');
    if (this.pubkey && this.pubkey.length !== 32) this.pubkey = null;
    const v = host.getAttribute('data-view');
    this.fixed = v === 'model' || v === 'camera' || v === 'lapse' ? v : null;
    this.debug = host.hasAttribute('data-debug');

    this.status = null;    // what the header shows: the signed body when verifying
    this.relay = null;     // the relay's view: link, last_seen, job, inventory
    this.verified = null;  // null unknown, true, false, 'unavailable'
    this.statusGen = 0;
    this.job = -1;
    this.current = null;
    this.cycleTimer = 0;
    this.pollTimer = 0;
    this.esErrors = 0;

    this.build();
    this.views = { model: new ModelView(this), camera: new CameraView(this), lapse: new LapseView(this) };
    host.addEventListener('click', () => this.next(true));
    document.addEventListener('visibilitychange', () => this.visibility());
    this.clock = setInterval(() => this.tick(), 1000);
    this.connect();
    this.pick();
  }

  build() {
    const h = this.host;
    h.classList.add('k2s');
    if (h.getAttribute('data-theme') === 'light') h.dataset.theme = 'light';
    if (h.clientHeight === 0) h.style.aspectRatio = '16 / 9';
    h.setAttribute('role', 'img');
    h.setAttribute('aria-label', 'Live 3D print status');
    this.stage = el('div', 'k2s-stage', h);
    this.msg = el('div', 'k2s-msg k2s-hide', h);
    const head = el('div', 'k2s-head', h);
    head.innerHTML = `<svg class="k2s-ring" viewBox="0 0 40 40" aria-hidden="true"><circle class="k2s-track" cx="20" cy="20" r="16"/><circle class="k2s-arc" cx="20" cy="20" r="16" stroke-dasharray="100.53" stroke-dashoffset="100.53"/><text x="20" y="20">–</text></svg>
      <div class="k2s-info"><div class="k2s-l1">Waiting for the printer</div><div class="k2s-l2">&nbsp;</div></div>
      <div class="k2s-right"><img class="k2s-badge k2s-hide" alt="" title="k2ctl"><span class="k2s-mark"></span><span class="k2s-sw"></span><span class="k2s-pill" data-s="idle">idle</span></div>`;
    this.arc = head.querySelector('.k2s-arc');
    this.pct = head.querySelector('text');
    this.l1 = head.querySelector('.k2s-l1');
    this.l2 = head.querySelector('.k2s-l2');
    this.pill = head.querySelector('.k2s-pill');
    this.sw = head.querySelector('.k2s-sw');
    this.mark = head.querySelector('.k2s-mark');
    // the k2ctl icon, from the relay like everything else; shown with the verified mark. A
    // site whose CSP blocks images from the relay just never sees it.
    this.badge = head.querySelector('.k2s-badge');
    this.badge.onerror = () => { this.badge.remove(); this.badge = null; };
    this.badge.src = new URL('/k2ctl-icon.png', this.origin).href;
    const foot = el('div', 'k2s-foot', h);
    foot.innerHTML = `<span class="k2s-tabs"><span data-v="model">Model</span><span data-v="camera">Camera</span><span data-v="lapse">Lapse</span></span><span class="k2s-note"></span>`;
    this.tabs = foot.querySelectorAll('.k2s-tabs span');
    this.note = foot.querySelector('.k2s-note');
  }

  // Networking: every URL is built from the data-k2share origin; nothing else.
  url(rel, params) {
    const u = new URL(this.path + '/' + rel, this.origin);
    if (this.key) u.searchParams.set('k', this.key);
    if (params) for (const k in params) u.searchParams.set(k, params[k]);
    if (u.origin !== this.origin) throw new Error('k2share: refusing a foreign origin');
    return u;
  }
  fetch(rel, init, params) {
    return fetch(this.url(rel, params), Object.assign({ cache: 'no-store', credentials: 'omit', mode: 'cors' }, init || {}));
  }

  connect() {
    if (typeof EventSource !== 'function') { this.poll(true); return; }
    let es;
    try { es = new EventSource(this.url('events')); } catch (e) { this.poll(true); return; }
    this.es = es;
    es.addEventListener('status', (e) => { this.esErrors = 0; this.poll(false); this.onStatus(JSON.parse(e.data)); });
    es.onerror = () => {
      // EventSource reconnects by itself; after three failures in a row fall back
      // to polling and try the stream again in a minute.
      if (++this.esErrors >= 3 && this.es === es) {
        es.close();
        this.es = null;
        this.poll(true);
        setTimeout(() => { if (!this.es) this.connect(); }, 60000);
      }
    };
  }
  poll(on) {
    if (on && !this.pollTimer) {
      const once = async () => {
        try {
          const r = await this.fetch('status.json', { headers: this.etag ? { 'If-None-Match': this.etag } : {} });
          if (r.status === 304) return;
          if (!r.ok) return;
          this.etag = r.headers.get('ETag') || '';
          this.onStatus(await r.json());
        } catch (e) { /* next tick */ }
      };
      once();
      this.pollTimer = setInterval(once, STATUS_POLL_MS);
    } else if (!on && this.pollTimer) {
      clearInterval(this.pollTimer);
      this.pollTimer = 0;
    }
  }
  visibility() {
    const hidden = document.hidden;
    for (const k in this.views) this.views[k].visible(!hidden && this.current === k);
  }

  async onStatus(v) {
    const gen = ++this.statusGen;
    let st = v;
    if (this.pubkey) {
      st = null;
      try {
        st = await this.verifyStatus(v);
        this.verified = st ? true : false;
      } catch (e) {
        this.verified = 'unavailable';
        st = v; // cannot verify on this page (no WebCrypto): shown, marked
      }
      if (gen !== this.statusGen) return; // a newer status arrived meanwhile
    }
    this.relay = v;
    this.status = st;
    if (v.job !== this.job) {
      this.job = v.job;
      for (const k in this.views) this.views[k].reset();
    }
    this.render();
    for (const k in this.views) this.views[k].onStatus();
    this.pick();
  }

  /** verifyStatus checks sig over signed and returns the status the printer signed. */
  async verifyStatus(v) {
    if (!v.sig || !v.signed) return null;
    const sig = b64d(v.sig), signed = b64d(v.signed);
    if (!(await verify(sig, signed, this.pubkey))) return null;
    let off, chanAt;
    if (startsWith(signed, 'K2S2')) { off = 46; chanAt = 6; }
    else if (startsWith(signed, 'blob')) { off = 4 + 16 + 16 + 8 + 1 + signed[44] + 4 + 4; chanAt = 4; }
    else return null;
    if (!sameBytes(signed, chanAt, this.channel)) return null; // signed for another channel
    const body = JSON.parse(td.decode(signed.subarray(off)));
    return body && typeof body === 'object' ? body : null;
  }

  /** verifyBlob checks a fetched blob against its X-K2S2-* headers. */
  async verifyBlob(resp, bytes) {
    if (!this.pubkey) return true;
    const h = (n) => resp.headers.get('X-K2S2-' + n) || '';
    const sig = b64d(h('Sig')), session = b64d(h('Session'));
    if (!sig || sig.length !== 64 || !session || session.length !== 16) return false;
    const kind = h('Kind');
    const aad = new Uint8Array(4 + 16 + 16 + 8 + 1 + kind.length + 8);
    const dv = new DataView(aad.buffer);
    aad.set([0x62, 0x6c, 0x6f, 0x62], 0);
    aad.set(this.channel, 4);
    aad.set(session, 20);
    dv.setBigUint64(36, BigInt(h('Seq') || '0'));
    aad[44] = kind.length;
    for (let i = 0; i < kind.length; i++) aad[45 + i] = kind.charCodeAt(i);
    dv.setUint32(45 + kind.length, Number(h('Index') || 0));
    dv.setUint32(49 + kind.length, Number(h('Job') || 0));
    const msg = new Uint8Array(aad.length + bytes.length);
    msg.set(aad, 0);
    msg.set(bytes, aad.length);
    try { return await verify(sig, msg, this.pubkey); } catch (e) { return this.verified === 'unavailable'; }
  }

  render() {
    const st = this.status, r = this.relay || {};
    const link = r.link || 'off';
    const p = st && st.progress > 0 ? Math.min(100, st.progress) : 0;
    this.arc.setAttribute('stroke-dashoffset', (100.53 * (1 - p / 100)).toFixed(2));
    this.pct.textContent = st && (st.state === 'printing' || st.state === 'paused' || st.state === 'complete') ? Math.round(p) + '%' : '–';
    if (!st) {
      this.l1.textContent = this.verified === false ? 'Status not verified' : 'Waiting for the printer';
      this.l2.innerHTML = '&nbsp;';
    } else if (st.state === 'printing' || st.state === 'paused') {
      this.l1.textContent = st.layer > 0 ? `Layer ${st.layer}${st.total_layers > 0 ? ' / ' + st.total_layers : ''}` : `${p.toFixed(1)} %`;
      const bits = [fmtLeft(st.time_left_s)];
      if (st.nozzle_c > 0) bits.push(st.nozzle_c + '°');
      if (st.bed_c > 0) bits.push('bed ' + st.bed_c + '°');
      this.l2.textContent = bits.filter(Boolean).join(' · ') || ' ';
    } else if (st.state === 'complete') {
      this.l1.textContent = 'Print finished';
      this.l2.textContent = st.total_layers > 0 ? st.total_layers + ' layers' : ' ';
    } else if (st.state === 'cancelled' || st.state === 'error') {
      this.l1.textContent = st.state === 'error' ? 'Print stopped on an error' : 'Print cancelled';
      this.l2.textContent = st.layer > 0 ? 'at layer ' + st.layer : ' ';
    } else {
      this.l1.textContent = 'Printer idle';
      this.l2.textContent = st.nozzle_c > 0 ? st.nozzle_c + '° · bed ' + st.bed_c + '°' : ' ';
    }
    let pill = st ? st.state : 'idle';
    if (link === 'off') pill = 'off';
    else if (link === 'lost') pill = 'lost';
    this.pill.dataset.s = pill;
    this.pill.textContent = pill === 'off' ? 'sharing off' : pill === 'lost' ? 'offline' : pill;
    const fil = (st && st.filament) || [];
    this.sw.innerHTML = fil.slice(0, 4).map((f) => `<i style="background:${/^#[0-9a-f]{6}$/i.test(f.color) ? f.color : '#666'}" title="${(f.type || '').replace(/[<>"&]/g, '')}"></i>`).join('');
    if (this.pubkey) {
      const v = this.verified;
      this.mark.dataset.v = v === true ? 'ok' : v === false ? 'bad' : '';
      this.mark.textContent = v === true ? '✓ verified' : v === false ? '✗ unverified' : v === 'unavailable' ? 'unverified (no WebCrypto)' : '…';
    }
    if (this.badge) this.badge.classList.toggle('k2s-hide', this.verified !== true);
    this.host.classList.toggle('k2s-dim', link === 'lost' || link === 'off' || this.verified === false);
    this.tick();
  }

  /** tick refreshes the clock-dependent text once a second. */
  tick() {
    const r = this.relay;
    if (!r) return;
    const now = Date.now();
    let note = '';
    switch (r.link) {
      case 'stale': note = 'last seen ' + fmtAgo(r.last_seen, now); break;
      case 'lost': note = 'printer offline since ' + fmtClock(r.last_seen); break;
      case 'off': note = 'sharing is off'; break;
      case 'ended': note = 'finished'; break;
    }
    if (this.debug) note += (note ? ' · ' : '') + `link ${r.link} · lost ${r.lost || 0} · job ${r.job}`;
    this.note.textContent = note;
    if (this.current === 'camera') this.views.camera.tick(now);
    if (this.verified === false && this.current) this.say('<b>Not verified</b><br>the relay sent something the printer did not sign');
  }

  say(html) {
    this.msg.innerHTML = html || '';
    this.msg.classList.toggle('k2s-hide', !html);
  }

  available() {
    const inv = (this.relay && this.relay.inventory) || {};
    const a = [];
    if (inv.has_path) a.push('model');
    if (inv.has_camera) a.push('camera');
    if (inv.lapse_frames > (inv.lapse_first || 0)) a.push('lapse');
    return a;
  }

  pick() {
    if (this.fixed) { this.show(this.fixed); return; }
    const a = this.available();
    if (!this.current || (a.length && !a.includes(this.current))) this.show(a[0] || 'model');
    if (!this.cycleTimer && !reducedMotion) this.cycleTimer = setInterval(() => this.next(false), CYCLE_MS);
  }

  next(byUser) {
    const a = this.available();
    if (this.fixed && !byUser) return;
    const pool = a.length ? a : ['model', 'camera', 'lapse'];
    const i = pool.indexOf(this.current);
    this.show(pool[(i + 1) % pool.length]);
    if (byUser && this.cycleTimer) {
      clearInterval(this.cycleTimer);
      this.cycleTimer = reducedMotion ? 0 : setInterval(() => this.next(false), CYCLE_MS);
    }
  }

  show(name) {
    if (this.current === name) return;
    if (this.current) this.views[this.current].visible(false);
    this.current = name;
    this.tabs.forEach((t) => t.classList.toggle('k2s-on', t.dataset.v === name));
    this.views[name].visible(!document.hidden);
    this.say('');
    this.views[name].onStatus();
  }
}

/** Model: three.js wireframe of path.bin drawn to the current progress. */
class ModelView {
  constructor(w) {
    this.w = w;
    this.canvas = el('canvas', 'k2s-hide', w.stage);
    this.shown = false;
    this.path = null;
    this.etag = '';
    this.loading = false;
    this.drawn = 0;
    this.target = 0;
    this.angle = 0.6;
    this.last = 0;
    this.raf = 0;
    this.verified = true;
  }
  reset() {
    this.path = null;
    this.etag = '';
    this.target = this.drawn = 0;
    if (this.geom) { for (const g of this.geom) g.dispose(); this.geom = null; }
    if (this.lines) { for (const l of this.lines) this.scene.remove(l); this.lines = null; }
    this.draw();
  }
  visible(on) {
    this.shown = on;
    this.canvas.classList.toggle('k2s-hide', !on);
    if (on) { this.init(); this.loop(); } else this.stop();
  }
  init() {
    if (this.renderer || this.failed) return;
    try {
      this.renderer = new WebGLRenderer({ canvas: this.canvas, antialias: true, alpha: true, powerPreference: 'low-power' });
    } catch (e) {
      this.failed = true;
      return;
    }
    this.renderer.setClearColor(0x000000, 0);
    this.scene = new Scene();
    this.camera = new PerspectiveCamera(38, 16 / 9, 1, 3000);
    this.center = new Vector3(0, 20, 0);
    this.radius = 320;
    this.grid();
    this.ro = new ResizeObserver(() => this.resize());
    this.ro.observe(this.w.host);
    this.resize();
  }
  resize() {
    if (!this.renderer) return;
    const w = this.w.host.clientWidth || 320, h = this.w.host.clientHeight || 180;
    this.renderer.setPixelRatio(Math.min(devicePixelRatio || 1, 2));
    this.renderer.setSize(w, h, false);
    this.camera.aspect = w / h;
    this.camera.updateProjectionMatrix();
    this.draw();
  }
  grid() {
    // The bed: lines every 10 mm, a brighter border, 262 mm square, printer y to -z.
    const lo = -1, hi = BED + 1, pts = [], border = [];
    for (let v = 0; v <= BED; v += 10) {
      pts.push(lo, 0, -v, hi, 0, -v, v, 0, -lo, v, 0, -hi);
    }
    border.push(lo, 0, -lo, hi, 0, -lo, hi, 0, -lo, hi, 0, -hi, hi, 0, -hi, lo, 0, -hi, lo, 0, -hi, lo, 0, -lo);
    const mk = (arr, opacity) => {
      const g = new BufferGeometry();
      g.setAttribute('position', new BufferAttribute(Float32Array.from(arr), 3));
      const m = new LineBasicMaterial({ color: new Color('#22d3ee'), transparent: true, opacity, depthWrite: false });
      const l = new LineSegments(g, m);
      l.position.set(-BED / 2, 0, BED / 2);
      this.scene.add(l);
    };
    mk(pts, 0.14);
    mk(border, 0.4);
  }
  onStatus() {
    const inv = (this.w.relay && this.w.relay.inventory) || {};
    if (inv.has_path && inv.path_etag !== this.etag && !this.loading) this.load(inv.path_etag);
    this.target = this.targetIndex();
    if (this.shown && !this.path) {
      this.w.say(inv.has_path ? 'loading the model…' : this.w.status && this.w.status.state === 'printing' ? 'no model shared for this print' : 'no model yet');
    }
    if (reducedMotion) this.draw();
  }
  async load(etag) {
    this.loading = true;
    try {
      let r = await this.w.fetch('path.bin');
      if (!r.ok) throw new Error('path ' + r.status);
      let bytes = new Uint8Array(await r.arrayBuffer());
      this.verified = await this.w.verifyBlob(r, bytes);
      if (!this.verified) throw new Error('path.bin failed verification');
      if (r.headers.get('X-K2S2-Encoding') === 'gzip') {
        if (typeof DecompressionStream === 'function') {
          const ds = new Blob([bytes]).stream().pipeThrough(new DecompressionStream('gzip'));
          bytes = new Uint8Array(await new Response(ds).arrayBuffer());
        } else {
          // No inflater here: take the transparently decoded form, which cannot be verified.
          r = await this.w.fetch('path.bin', {}, { inflate: '1' });
          bytes = new Uint8Array(await r.arrayBuffer());
          this.verified = !this.w.pubkey;
        }
      }
      this.path = decodePath(bytes);
      this.etag = etag;
      this.build();
      this.target = this.targetIndex();
      if (reducedMotion) this.drawn = this.target;
      if (this.w.current === 'model') this.w.say('');
    } catch (e) {
      this.path = null;
      if (this.w.current === 'model') this.w.say('<b>Model unavailable</b><br>' + String(e.message || e).replace(/[<>&]/g, ''));
    } finally {
      this.loading = false;
      this.draw();
    }
  }
  build() {
    if (!this.renderer) return;
    const p = this.path, n = p.count;
    const pos = new Float32Array(n * 6), col = new Float32Array(n * 6);
    const tools = p.colors.length ? p.colors.map((c) => new Color(c)) : [new Color('#8fa4ba')];
    const typeWeight = p.types.map((t) => {
      t = t.toLowerCase();
      if (/support|skirt|brim|custom/.test(t)) return 0.35;
      if (/infill|sparse/.test(t)) return 0.5;
      if (/internal|inner/.test(t)) return 0.75;
      return 1;
    });
    const cx = BED / 2, cy = BED / 2, xyz = p.xyz;
    for (let i = 0; i < n; i++) {
      const b = i * 6;
      pos[b] = xyz[b] - cx; pos[b + 1] = xyz[b + 2]; pos[b + 2] = -(xyz[b + 1] - cy);
      pos[b + 3] = xyz[b + 3] - cx; pos[b + 4] = xyz[b + 5]; pos[b + 5] = -(xyz[b + 4] - cy);
      const c = tools[p.tool[i] % tools.length], k = typeWeight[p.type[i]] || 1;
      col[b] = col[b + 3] = c.r * k; col[b + 1] = col[b + 4] = c.g * k; col[b + 2] = col[b + 5] = c.b * k;
    }
    const posAttr = new BufferAttribute(pos, 3), colAttr = new BufferAttribute(col, 3);
    const mk = (mat) => { const g = new BufferGeometry(); g.setAttribute('position', posAttr); g.setAttribute('color', colAttr); g.setDrawRange(0, 0); return g; };
    const base = mk(), top = mk(), glow = mk();
    this.geom = [base, top, glow];
    this.lines = [
      new LineSegments(base, new LineBasicMaterial({ vertexColors: true, transparent: true, opacity: 0.55 })),
      new LineSegments(top, new LineBasicMaterial({ vertexColors: true })),
      new LineSegments(glow, new LineBasicMaterial({ color: new Color('#22d3ee'), transparent: true, opacity: 0.45, blending: AdditiveBlending, depthWrite: false })),
    ];
    for (const l of this.lines) this.scene.add(l);
    // Frame the model: its bbox when sane, else the bed.
    const bb = p.bbox, ok = bb[3] > bb[0] && bb[4] > bb[1] && bb[5] >= bb[2];
    const sx = ok ? bb[3] - bb[0] : BED, sy = ok ? bb[4] - bb[1] : BED, sz = ok ? bb[5] - bb[2] : 50;
    this.center = ok ? new Vector3((bb[0] + bb[3]) / 2 - cx, (bb[2] + bb[5]) / 2, -((bb[1] + bb[4]) / 2 - cy)) : new Vector3(0, 25, 0);
    this.radius = Math.max(60, Math.max(sx, sy, sz * 1.4) * 1.5 + 30);
  }
  targetIndex() {
    const p = this.path, st = this.w.status;
    if (!p || !st) return 0;
    if (st.state === 'complete') return p.count;
    if (st.state === 'idle') return 0;
    if (st.layer > 0) return Math.min(p.count, layerStart(p, st.layer));
    return Math.round(p.count * Math.min(100, Math.max(0, st.progress || 0)) / 100);
  }
  loop() {
    if (this.raf || !this.renderer) return;
    const step = (t) => {
      this.raf = 0;
      if (!this.shown) return;
      const dt = this.last ? Math.min(0.1, (t - this.last) / 1000) : 0;
      this.last = t;
      if (!reducedMotion) this.angle += dt * (2 * Math.PI / 60); // one turn a minute
      if (Math.abs(this.target - this.drawn) > 0.5) this.drawn += reducedMotion ? this.target - this.drawn : (this.target - this.drawn) * Math.min(1, dt * 4);
      else this.drawn = this.target;
      this.draw();
      if (!reducedMotion || Math.abs(this.target - this.drawn) > 0.5) this.raf = requestAnimationFrame(step);
    };
    this.raf = requestAnimationFrame(step);
  }
  stop() {
    if (this.raf) cancelAnimationFrame(this.raf);
    this.raf = 0;
    this.last = 0;
  }
  draw() {
    if (!this.renderer || !this.shown) return;
    const el = 0.55;
    this.camera.position.set(
      this.center.x + Math.cos(this.angle) * Math.cos(el) * this.radius,
      this.center.y + Math.sin(el) * this.radius,
      this.center.z + Math.sin(this.angle) * Math.cos(el) * this.radius);
    this.camera.lookAt(this.center);
    if (this.path && this.geom) {
      const p = this.path, end = Math.round(this.drawn);
      // The layer being printed (the last drawn one) is brighter and glows.
      let layerAt = end > 0 ? p.layer[end - 1] : 0;
      let start = layerStart(p, layerAt);
      if (start >= end) start = Math.max(0, end - 1);
      this.geom[0].setDrawRange(0, start * 2);
      this.geom[1].setDrawRange(start * 2, (end - start) * 2);
      this.geom[2].setDrawRange(start * 2, (end - start) * 2);
    }
    this.renderer.render(this.scene, this.camera);
  }
}

/** Camera: the still, refreshed when its ETag changes, with a live dot. */
class CameraView {
  constructor(w) {
    this.w = w;
    this.img = el('img', 'k2s-hide', w.stage);
    this.img.alt = 'Camera';
    this.dot = document.createElement('span');
    this.dot.className = 'k2s-live k2s-hide';
    w.note.parentNode.insertBefore(this.dot, w.note);
    this.etag = '';
    this.when = 0;
    this.timer = 0;
    this.shown = false;
  }
  reset() { this.etag = ''; this.when = 0; this.set(null); }
  visible(on) {
    this.shown = on;
    this.img.classList.toggle('k2s-hide', !on);
    this.dot.classList.toggle('k2s-hide', !on);
    if (on) { this.refresh(); this.timer = this.timer || setInterval(() => this.refresh(), CAMERA_POLL_MS); }
    else if (this.timer) { clearInterval(this.timer); this.timer = 0; }
  }
  onStatus() {
    const inv = (this.w.relay && this.w.relay.inventory) || {};
    if (!inv.has_camera) {
      if (this.shown) this.w.say(this.w.status && this.w.status.state === 'printing' ? 'camera is off' : 'no camera picture');
      return;
    }
    if (inv.camera_etag && inv.camera_etag !== this.etag && this.shown) this.refresh();
  }
  async refresh() {
    const inv = (this.w.relay && this.w.relay.inventory) || {};
    if (!inv.has_camera || this.busy) return;
    this.busy = true;
    try {
      const r = await this.w.fetch('camera.jpg', { headers: this.etag ? { 'If-None-Match': '"' + this.etag + '"' } : {} });
      if (r.status === 304) return;
      if (!r.ok) return;
      const bytes = new Uint8Array(await r.arrayBuffer());
      if (!(await this.w.verifyBlob(r, bytes))) { if (this.shown) this.w.say('<b>Not verified</b><br>camera picture'); return; }
      this.etag = (r.headers.get('ETag') || '').replace(/"/g, '');
      this.when = Date.parse(r.headers.get('Last-Modified') || '') || Date.now();
      this.set(new Blob([bytes], { type: 'image/jpeg' }));
      if (this.shown) this.w.say('');
    } catch (e) { /* next poll */ } finally { this.busy = false; }
  }
  set(blob) {
    if (this.url) URL.revokeObjectURL(this.url);
    this.url = blob ? URL.createObjectURL(blob) : '';
    this.img.src = this.url;
  }
  tick(now) {
    // The dot fades when the picture is older than a minute.
    this.dot.classList.toggle('k2s-old', !this.when || now - this.when > 60000);
  }
}

/** Lapse: the frames so far looping at 6 fps, holding on the newest. */
class LapseView {
  constructor(w) {
    this.w = w;
    this.img = el('img', 'k2s-hide', w.stage);
    this.img.alt = 'Timelapse';
    this.frames = new Map(); // n -> object URL
    this.first = 0;
    this.count = 0;
    this.at = 0;
    this.timer = 0;
    this.shown = false;
    this.fetching = false;
  }
  reset() {
    for (const u of this.frames.values()) URL.revokeObjectURL(u);
    this.frames.clear();
    this.first = this.count = this.at = 0;
    this.img.removeAttribute('src');
  }
  visible(on) {
    this.shown = on;
    this.img.classList.toggle('k2s-hide', !on);
    if (on) { this.fill(); this.play(); } else if (this.timer) { clearTimeout(this.timer); this.timer = 0; }
  }
  onStatus() {
    const inv = (this.w.relay && this.w.relay.inventory) || {};
    this.first = inv.lapse_first || 0;
    this.count = inv.lapse_frames || 0;
    if (this.shown) {
      if (this.count <= this.first) this.w.say('no timelapse yet');
      this.fill();
    }
  }
  /** wanted lists the frame indices to keep: all of them, or every k-th past LAPSE_KEEP. */
  wanted() {
    const n = this.count - this.first;
    if (n <= 0) return [];
    const step = Math.max(1, Math.ceil(n / LAPSE_KEEP)), out = [];
    for (let i = this.first; i < this.count; i += step) out.push(i);
    if (out[out.length - 1] !== this.count - 1) out.push(this.count - 1);
    return out;
  }
  async fill() {
    if (this.fetching || !this.shown) return;
    this.fetching = true;
    try {
      for (const n of this.wanted()) {
        if (!this.shown) break;
        if (this.frames.has(n)) continue;
        const r = await this.w.fetch('lapse/' + n + '.jpg');
        if (r.status === 404) continue; // evicted already
        if (!r.ok) break;
        const bytes = new Uint8Array(await r.arrayBuffer());
        if (!(await this.w.verifyBlob(r, bytes))) continue;
        this.frames.set(n, URL.createObjectURL(new Blob([bytes], { type: 'image/jpeg' })));
        if (this.frames.size === 1) { this.w.say(''); this.show(n); }
      }
      // Drop frames no longer wanted (sampled out).
      const keep = new Set(this.wanted());
      for (const [n, u] of this.frames) if (!keep.has(n)) { URL.revokeObjectURL(u); this.frames.delete(n); }
    } catch (e) { /* retry on next status */ } finally { this.fetching = false; }
  }
  show(n) { const u = this.frames.get(n); if (u && this.img.getAttribute('src') !== u) this.img.src = u; }
  play() {
    if (this.timer) clearTimeout(this.timer);
    const step = () => {
      this.timer = 0;
      if (!this.shown) return;
      const keys = [...this.frames.keys()].sort((a, b) => a - b);
      let wait = 1000 / LAPSE_FPS;
      if (keys.length) {
        if (reducedMotion) { this.show(keys[keys.length - 1]); wait = 2000; }
        else {
          if (this.at >= keys.length) this.at = 0;
          this.show(keys[this.at]);
          if (this.at === keys.length - 1) wait = LAPSE_HOLD_MS;
          this.at++;
        }
      }
      this.timer = setTimeout(step, wait);
    };
    step();
  }
}

function mount(root) {
  if (!document.getElementById('k2s-css')) {
    const s = document.createElement('style');
    s.id = 'k2s-css';
    s.textContent = CSS;
    document.head.appendChild(s);
  }
  const out = [];
  (root || document).querySelectorAll('[data-k2share]').forEach((h) => {
    if (h.k2share) return;
    try { h.k2share = new Widget(h); out.push(h.k2share); } catch (e) { console.error('k2share:', e); }
  });
  return out;
}

if (typeof document !== 'undefined') {
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', () => mount());
  else mount();
  window.k2share = { mount, decodePath, verify, version: VERSION };
}
