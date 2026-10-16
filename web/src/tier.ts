import { reducedMotion } from './motion'

// How much flash this viewer gets. Decided once per page load:
//   full   real GPU: bloom, glow lines, particles, tilt, spotlight, everything
//   lite   WebGL on a weak/low-power device, or reduced motion:
//          plain 3D (no bloom, no glow, no floor or scan plane), a thin particle field,
//          no tilt or spotlight
//   basic  no WebGL, or only a software renderer: the model is drawn flat in a 2D canvas,
//          no particles
// ?fx=full|lite|basic in the URL, or the footer picker, overrides the guess and is
// remembered per browser. ?fx=auto clears it.
export type Fx = 'full' | 'lite' | 'basic'
const KEY = 'k2ctl.fx'

export type FxInfo = { tier: Fx; auto: Fx; reason: string; forced: boolean }
let info: FxInfo | null = null

function detect(): { tier: Fx; reason: string; gl: boolean } {
  let gl: WebGLRenderingContext | WebGL2RenderingContext | null = null
  try {
    const c = document.createElement('canvas')
    gl = (c.getContext('webgl2') || c.getContext('webgl')) as WebGLRenderingContext | null
  } catch { gl = null }
  if (!gl) return { tier: 'basic', reason: 'no WebGL in this browser', gl: false }
  let renderer = ''
  try {
    const ext = gl.getExtension('WEBGL_debug_renderer_info')
    renderer = String(ext ? gl.getParameter(ext.UNMASKED_RENDERER_WEBGL) : gl.getParameter(gl.RENDERER))
  } catch { /* some browsers hide it */ }
  const lose = gl.getExtension('WEBGL_lose_context'); lose?.loseContext()
  // A software renderer draws a big toolpath at seconds per frame: the flat 2D view is faster.
  if (/swiftshader|llvmpipe|softpipe|software|basic render|microsoft basic/i.test(renderer)) return { tier: 'basic', reason: `software renderer (${renderer})`, gl: true }
  const cores = navigator.hardwareConcurrency || 0
  const mem = (navigator as Navigator & { deviceMemory?: number }).deviceMemory || 0
  if ((cores && cores <= 2) || (mem && mem <= 2)) return { tier: 'lite', reason: `small device (${cores || '?'} cores, ${mem || '?'} GB)`, gl: true }
  if (reducedMotion()) return { tier: 'lite', reason: 'reduced motion is on', gl: true }
  return { tier: 'full', reason: renderer ? `GPU: ${renderer}` : 'WebGL available', gl: true }
}

function override(): Fx | null {
  try {
    const q = new URLSearchParams(location.search).get('fx')
    if (q === 'auto') { localStorage.removeItem(KEY); return null }
    if (q === 'full' || q === 'lite' || q === 'basic') { localStorage.setItem(KEY, q); return q }
    const s = localStorage.getItem(KEY)
    if (s === 'full' || s === 'lite' || s === 'basic') return s
  } catch { /* storage blocked */ }
  return null
}

export function fxInfo(): FxInfo {
  if (info) return info
  const d = detect()
  const o = override()
  // a choice wins, except 3D on a browser with no WebGL at all
  const tier = o && (d.gl || o === 'basic') ? o : d.tier
  info = { tier, auto: d.tier, reason: d.reason, forced: !!o && tier === o && o !== d.tier }
  return info
}

export const fxTier = (): Fx => fxInfo().tier

/** Saves a choice (or 'auto') and reloads, since the 3D scene is built once per load. */
export function setFx(v: Fx | 'auto') {
  try { if (v === 'auto') localStorage.removeItem(KEY); else localStorage.setItem(KEY, v) } catch { /* ignore */ }
  const u = new URL(location.href); u.searchParams.delete('fx')
  location.replace(u.toString())
}
