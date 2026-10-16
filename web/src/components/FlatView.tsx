import { useEffect, useRef, useState } from 'react'
import type { ParseResult } from '../gcode.worker'

// The model drawn with Canvas 2D, for viewers without WebGL (the "basic" effects tier).
// Same toolpath and colors as the 3D view, from a fixed isometric or top-down angle, up to
// the chosen layer. Big files are thinned below the current layer so a redraw stays fast;
// the current layer is always drawn in full.

const BUDGET = 250_000 // segments per redraw

type Props = { result: ParseResult | null; layer: number; mode: string; colorsFor: (r: ParseResult, mode: never) => Float32Array }

export default function FlatView({ result, layer, mode, colorsFor }: Props) {
  const ref = useRef<HTMLCanvasElement>(null)
  const [view, setView] = useState<'iso' | 'top'>('iso')
  const [size, setSize] = useState({ w: 0, h: 0 })

  useEffect(() => {
    const cv = ref.current?.parentElement
    if (!cv) return
    const ro = new ResizeObserver(() => setSize({ w: cv.clientWidth, h: cv.clientHeight }))
    ro.observe(cv)
    return () => ro.disconnect()
  }, [])

  const colors = useRef<{ r: ParseResult | null; mode: string; c: Float32Array | null }>({ r: null, mode: '', c: null })

  useEffect(() => {
    const cv = ref.current
    if (!cv || !size.w || !size.h) return
    const dpr = Math.min(2, window.devicePixelRatio || 1)
    cv.width = Math.floor(size.w * dpr); cv.height = Math.floor(size.h * dpr)
    cv.style.width = size.w + 'px'; cv.style.height = size.h + 'px'
    const ctx = cv.getContext('2d')
    if (!ctx) return
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    ctx.fillStyle = '#03050a'; ctx.fillRect(0, 0, size.w, size.h)
    if (!result || !result.pos.length) return

    if (colors.current.r !== result || colors.current.mode !== mode) {
      colors.current = { r: result, mode, c: colorsFor(result, mode as never) }
    }
    const col = colors.current.c!
    const [x0, y0, z0, x1, y1, z1] = result.bbox
    const cx = (x0 + x1) / 2, cy = (y0 + y1) / 2
    const c30 = Math.cos(Math.PI / 6), s30 = Math.sin(Math.PI / 6)
    const proj = view === 'iso'
      ? (x: number, y: number, z: number): [number, number] => [((x - cx) - (y - cy)) * c30, ((x - cx) + (y - cy)) * s30 - (z - z0)]
      : (x: number, y: number): [number, number] => [x - cx, cy - y]
    // fit the projected bounding box into the canvas
    let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity
    for (const x of [x0, x1]) for (const y of [y0, y1]) for (const z of [z0, z1]) {
      const [px, py] = proj(x, y, z)
      minX = Math.min(minX, px); maxX = Math.max(maxX, px); minY = Math.min(minY, py); maxY = Math.max(maxY, py)
    }
    const pad = 24
    const k = Math.min((size.w - 2 * pad) / Math.max(1, maxX - minX), (size.h - 2 * pad) / Math.max(1, maxY - minY))
    const ox = size.w / 2 - k * (minX + maxX) / 2, oy = size.h / 2 - k * (minY + maxY) / 2

    // segments up to the layer; layers are in file order
    const L = result.layer, n = L.length
    let end = n
    if (layer < result.layers - 1) { let lo = 0, hi = n; while (lo < hi) { const m = (lo + hi) >> 1; if (L[m] <= layer) lo = m + 1; else hi = m } end = lo }
    let curStart = end
    while (curStart > 0 && L[curStart - 1] === layer) curStart--
    const step = Math.max(1, Math.ceil(curStart / BUDGET))

    // one path per color: setting strokeStyle per segment is what makes canvas slow
    const paths = new Map<string, Path2D>()
    const P = result.pos
    const add = (i: number, alpha: boolean) => {
      const r = Math.round(col[i * 6] * 15), g = Math.round(col[i * 6 + 1] * 15), b = Math.round(col[i * 6 + 2] * 15)
      const key = `${alpha ? 'a' : 'b'}${r},${g},${b}`
      let p = paths.get(key)
      if (!p) { p = new Path2D(); paths.set(key, p) }
      const [ax, ay] = proj(P[i * 6], P[i * 6 + 1], P[i * 6 + 2])
      const [bx, by] = proj(P[i * 6 + 3], P[i * 6 + 4], P[i * 6 + 5])
      p.moveTo(ox + k * ax, oy + k * ay); p.lineTo(ox + k * bx, oy + k * by)
    }
    for (let i = 0; i < curStart; i += step) add(i, true)
    for (let i = curStart; i < end; i++) add(i, false)
    ctx.lineWidth = view === 'iso' ? 0.8 : 1
    ctx.lineCap = 'round'
    for (const [key, p] of paths) {
      const [r, g, b] = key.slice(1).split(',').map(v => Math.round(Number(v) * 17))
      ctx.strokeStyle = `rgb(${r},${g},${b})`
      ctx.globalAlpha = key[0] === 'a' ? 0.8 : 1
      ctx.stroke(p)
    }
    ctx.globalAlpha = 1
    void z1
  }, [result, layer, mode, view, size, colorsFor])

  return (
    <>
      <canvas ref={ref} className="model-flat" aria-label="toolpath, flat view" />
      <div className="model-flat-tools">
        <button className={`btn small ${view === 'iso' ? 'on' : ''}`} onClick={() => setView('iso')}>iso</button>
        <button className={`btn small ${view === 'top' ? 'on' : ''}`} onClick={() => setView('top')}>top</button>
        <span>flat view (no WebGL)</span>
      </div>
    </>
  )
}
