import { useEffect, useRef, useState } from 'react'
import { act, useStore } from '../engine/store'
import { termColor } from '../engine/terms'
import type { Flight, Frame, NodeView } from '../engine/types'

const W = 900
const H = 470
const CX = 415
const CY = 246
const YOU = { x: 838, y: 246 }

const at = (id: number) => {
  if (id === 0) return YOU
  const a = -Math.PI / 2 + ((id - 1) * 2 * Math.PI) / 5
  return { x: CX + 268 * Math.cos(a), y: CY + 172 * Math.sin(a) }
}

const PAIRS = [1, 2, 3, 4, 5].flatMap((a) => [1, 2, 3, 4, 5].filter((b) => b > a).map((b) => [a, b] as const))

type P = { x: number; y: number }
const side = (a: P, b: P, c: P) => (b.x - a.x) * (c.y - a.y) - (b.y - a.y) * (c.x - a.x)
const crosses = (a: P, b: P, c: P, d: P) => side(a, b, c) * side(a, b, d) < 0 && side(c, d, a) * side(c, d, b) < 0

/** A plate with clipped corners. */
const plate = (w: number, h: number, c: number) =>
  `M${-w + c} ${-h}H${w - c}L${w} ${-h + c}V${h - c}L${w - c} ${h}H${-w + c}L${-w} ${h - c}V${-h + c}Z`

export function Stage() {
  const frame = useStore((s) => s.frame)
  const mode = useStore((s) => s.mode)
  const [menu, setMenu] = useState<number | null>(null)
  const [blade, setBlade] = useState<P[] | null>(null)
  const svg = useRef<SVGSVGElement>(null)
  const small = useSmall()
  if (!frame) return <div className="aspect-[900/470] w-full" />

  const point = (e: React.PointerEvent): P => {
    const r = svg.current!.getBoundingClientRect()
    return { x: ((e.clientX - r.left) / r.width) * W, y: ((e.clientY - r.top) / r.height) * H }
  }
  const isCut = (a: number, b: number) => frame.nodes[a - 1].cut.includes(b) || frame.nodes[b - 1].cut.includes(a)

  const slice = (e: React.PointerEvent) => {
    if (!blade) return
    const p = point(e)
    const q = blade[blade.length - 1]
    if (Math.hypot(p.x - q.x, p.y - q.y) < 6) return
    for (const [a, b] of PAIRS) {
      if (!isCut(a, b) && crosses(q, p, at(a), at(b))) void act({ do: 'link', node: a, peer: b, on: true })
    }
    setBlade([...blade.slice(-14), p])
  }

  return (
    <div className="relative">
      <svg
        ref={svg} viewBox={`0 0 ${W} ${H}`} className="block w-full select-none" style={{ touchAction: 'pan-y' }}
        role="group" aria-label="The five servers and the network between them"
        onPointerDown={(e) => {
          setMenu(null)
          e.currentTarget.setPointerCapture(e.pointerId)
          setBlade([point(e)])
        }}
        onPointerMove={slice}
        onPointerUp={() => setBlade(null)}
        onPointerCancel={() => setBlade(null)}
      >
        <defs>
          <pattern id="hatch" width="9" height="9" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
            <rect width="9" height="9" fill="#bcc5c9" /><rect width="2.5" height="9" fill="#a2adb3" />
          </pattern>
        </defs>

        {PAIRS.map(([a, b]) => (
          <Link key={`${a}-${b}`} a={a} b={b} cut={isCut(a, b)}
            dead={!frame.nodes[a - 1].up || !frame.nodes[b - 1].up}
            rate={(frame.traffic ?? []).filter((t) => (t.from === a && t.to === b) || (t.from === b && t.to === a)).reduce((s, t) => s + t.rate, 0)} />
        ))}

        {mode === 'private' && (
          <g transform={`translate(${YOU.x} ${YOU.y})`}>
            <circle r="26" fill="none" stroke="#12181b" strokeWidth="2" />
            <text textAnchor="middle" y="6" className="font-stamp" fontWeight="800" fontSize="19">YOU</text>
          </g>
        )}
        {frame.nodes.map((n) => (
          <Server key={n.id} n={n} scale={small ? 1.4 : 1} open={menu === n.id} onOpen={() => setMenu(menu === n.id ? null : n.id)} />
        ))}
        {blade && blade.length > 1 && (
          <polyline points={blade.map((p) => `${p.x},${p.y}`).join(' ')} fill="none" stroke="#12181b" strokeWidth="3" strokeLinecap="round" pointerEvents="none" />
        )}
      </svg>
      {mode === 'private' && <Sparks />}
      {menu !== null && <Menu n={frame.nodes[menu - 1]} frame={frame} close={() => setMenu(null)} />}
    </div>
  )
}

/** On a phone the servers are drawn larger, so that their labels stay readable. */
function useSmall() {
  const [small, setSmall] = useState(() => matchMedia('(max-width: 640px)').matches)
  useEffect(() => {
    const q = matchMedia('(max-width: 640px)')
    const on = () => setSmall(q.matches)
    q.addEventListener('change', on)
    return () => q.removeEventListener('change', on)
  }, [])
  return small
}

function Link({ a, b, cut, dead, rate }: { a: number; b: number; cut: boolean; dead: boolean; rate: number }) {
  const p = at(a)
  const q = at(b)
  const mid = { x: (p.x + q.x) / 2, y: (p.y + q.y) / 2 }
  if (!cut) {
    return (
      <g pointerEvents="none">
        <line x1={p.x} y1={p.y} x2={q.x} y2={q.y} stroke="#12181b" strokeWidth={dead ? 1 : 1.6} opacity={dead ? 0.13 : 0.34} />
        {rate > 1 && (
          <line x1={p.x} y1={p.y} x2={q.x} y2={q.y} stroke="#1f5673" strokeWidth={Math.min(7, 1.5 + Math.log2(rate) / 2)} strokeDasharray="2 14" strokeLinecap="round">
            <animate attributeName="stroke-dashoffset" from="0" to="-32" dur="0.9s" repeatCount="indefinite" />
          </line>
        )}
      </g>
    )
  }
  const lerp = (t: number) => ({ x: p.x + (q.x - p.x) * t, y: p.y + (q.y - p.y) * t })
  const l = lerp(0.41)
  const r = lerp(0.59)
  const repair = () => void act({ do: 'link', node: a, peer: b, on: false })
  return (
    <g role="button" tabIndex={0} aria-label={`Repair the link between N${a} and N${b}`} style={{ cursor: 'pointer' }}
      onPointerDown={(e) => e.stopPropagation()} onClick={repair}
      onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), repair())}>
      <title>Cut. Select to repair.</title>
      <line x1={p.x} y1={p.y} x2={l.x} y2={l.y} stroke="#12181b" strokeWidth="1.6" strokeDasharray="3 7" opacity="0.5" />
      <line x1={r.x} y1={r.y} x2={q.x} y2={q.y} stroke="#12181b" strokeWidth="1.6" strokeDasharray="3 7" opacity="0.5" />
      <circle cx={mid.x} cy={mid.y} r="15" fill="#cfd5d8" />
      <path d={`M${mid.x - 6} ${mid.y - 6}l12 12m0 -12l-12 12`} stroke="#a92f04" strokeWidth="3.5" />
    </g>
  )
}

const LABEL: Record<NodeView['role'], string> = {
  leader: 'Leader', follower: 'Follower', candidate: 'Wants votes', 'pre-candidate': 'No leader?', down: 'Down',
}

function Server({ n, scale, open, onOpen }: { n: NodeView; scale: number; open: boolean; onOpen: () => void }) {
  const p = at(n.id)
  const lead = n.role === 'leader'
  const voting = n.role === 'candidate' || n.role === 'pre-candidate'
  const color = n.up ? termColor(n.term) : '#a2adb3'
  const [w, h] = lead ? [78, 58] : [66, 48]
  const ink = lead ? '#f2f5f6' : n.up ? '#12181b' : '#414e55'
  return (
    <g transform={`translate(${p.x} ${p.y}) scale(${scale})`} role="button" tabIndex={0} aria-expanded={open}
      aria-label={`Server N${n.id}, ${LABEL[n.role]}${n.up ? `, term ${n.term}` : ''}${n.slow ? ', slow' : ''}`}
      style={{ cursor: 'pointer' }}
      onPointerDown={(e) => e.stopPropagation()} onClick={onOpen}
      onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), onOpen())}>
      <path d={plate(w + 7, h + 7, 19)} fill={n.up ? color : 'none'} stroke={n.up ? 'none' : '#6c7a81'} strokeWidth="1.5" strokeDasharray="6 6" style={{ transition: 'fill .5s' }} />
      <path d={plate(w, h, 15)} fill={lead ? '#12181b' : n.up ? '#eef2f3' : 'url(#hatch)'} />
      <text textAnchor="middle" y={lead ? -2 : -1} fill={ink} className="font-stamp" fontWeight="900" fontSize={lead ? 50 : 40}>N{n.id}</text>
      <text textAnchor="middle" y={lead ? 22 : 18} fill={ink} fontSize="15" fontWeight="600">{LABEL[n.role]}</text>
      {n.up && !voting && (
        <text textAnchor="middle" y={lead ? 41 : 35} fill={ink} opacity="0.8" fontSize="13" className="font-mono">term {n.term}</text>
      )}
      {voting && [0, 1, 2].map((i) => (
        <rect key={i} x={-25 + i * 18} y="26" width="14" height="9" fill={i < n.votes ? '#12181b' : 'none'} stroke="#12181b" strokeWidth="1.5" />
      ))}
      {n.slow && n.up && (
        <g transform={`translate(${w - 8} ${-h - 2})`}>
          <rect x="-24" y="-11" width="48" height="22" fill="#d8b13f" />
          <text textAnchor="middle" y="5" fontSize="13" fontWeight="700" fill="#12181b">slow</text>
        </g>
      )}
    </g>
  )
}

function Menu({ n, frame, close }: { n: NodeView; frame: Frame; close: () => void }) {
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    box.current?.querySelector('button')?.focus()
    const esc = (e: KeyboardEvent) => e.key === 'Escape' && close()
    addEventListener('keydown', esc)
    return () => removeEventListener('keydown', esc)
  }, [close])
  const p = at(n.id)
  const alone = n.cut.length === frame.nodes.length - 1
  const run = (a: Parameters<typeof act>[0]) => { void act(a); close() }
  const below = p.y < H / 2 + 40
  return (
    <div ref={box} className="absolute z-20 flex w-52 flex-col gap-1 bg-ink p-2 text-[15px] text-white"
      style={{
        left: `clamp(0px, calc(${(p.x / W) * 100}% - 6.5rem), calc(100% - 13rem))`,
        ...(below ? { top: `${((p.y + 68) / H) * 100}%` } : { bottom: `${((H - p.y + 68) / H) * 100}%` }),
      }}>
      {(n.up
        ? [
            { label: 'Cut its power', a: { do: 'kill', node: n.id } as const },
            { label: n.slow ? 'Normal speed' : 'Make it slow', a: { do: 'slow', node: n.id, on: !n.slow } as const },
            alone ? { label: 'Repair all links', a: { do: 'heal' } as const }
              : { label: 'Cut it off from the others', a: { do: 'isolate', group: [n.id] } as const },
          ]
        : [{ label: 'Power it on', a: { do: 'restart', node: n.id } as const }]
      ).map((o) => (
        <button key={o.label} className="px-3 py-2 text-left font-medium hover:bg-white/15 focus-visible:outline-ember" onClick={() => run(o.a)}>{o.label}</button>
      ))}
      <p className="num px-3 pb-1 pt-1 text-xs text-white/70">
        {n.up ? `log ${n.last}, confirmed ${n.commit}` : 'its disk is intact'}
      </p>
    </div>
  )
}

/** Messages in flight, drawn on a canvas so sixty frames a second stay cheap. */
function Sparks() {
  const ref = useRef<HTMLCanvasElement>(null)
  useEffect(() => {
    const cv = ref.current!
    const ctx = cv.getContext('2d')!
    let id = 0
    let drawn: Frame | null = null
    let size = ''
    const draw = () => {
      id = requestAnimationFrame(draw)
      const f = useStore.getState().frame
      const dpr = Math.min(devicePixelRatio, 2)
      const w = Math.round(cv.clientWidth * dpr)
      const h = Math.round(cv.clientHeight * dpr)
      if (!f || (f === drawn && size === `${w}x${h}`)) return
      drawn = f
      size = `${w}x${h}`
      if (cv.width !== w || cv.height !== h) { cv.width = w; cv.height = h }
      ctx.setTransform(w / W, 0, 0, h / H, 0, 0)
      ctx.clearRect(0, 0, W, H)
      for (const m of f.flights) spark(ctx, m, f.now)
    }
    draw()
    return () => cancelAnimationFrame(id)
  }, [])
  return <canvas ref={ref} className="pointer-events-none absolute inset-0 h-full w-full" aria-hidden />
}

function spark(ctx: CanvasRenderingContext2D, m: Flight, now: number) {
  const a = at(m.from)
  const b = at(m.to)
  const len = Math.hypot(b.x - a.x, b.y - a.y)
  const ux = (b.x - a.x) / len
  const uy = (b.y - a.y) / len
  const from = m.from === 0 ? 28 : 58
  const run = len - from - (m.to === 0 ? 28 : 58)
  let t = Math.min(1, (now - m.sent) / Math.max(1, m.arrives - m.sent))
  let fade = 1
  if (m.lost) { // breaks up half way
    fade = Math.max(0, 1 - Math.max(0, t - 0.4) * 2.4)
    t = Math.min(t, 0.5)
  }
  // The two directions of a link keep to their own side.
  const x = a.x + ux * (from + run * t) - uy * 5
  const y = a.y + uy * (from + run * t) + ux * 5
  ctx.globalAlpha = fade
  if (m.lost && t >= 0.5) {
    ctx.strokeStyle = '#a92f04'
    ctx.lineWidth = 2
    ctx.beginPath()
    for (let i = 0; i < 4; i++) {
      const g = i * 1.57 + 0.6
      const r = 5 + (1 - fade) * 14
      ctx.moveTo(x + Math.cos(g) * r, y + Math.sin(g) * r)
      ctx.lineTo(x + Math.cos(g) * (r + 5), y + Math.sin(g) * (r + 5))
    }
    ctx.stroke()
  } else if (m.kind === 'append' && m.entries > 0) {
    const tail = Math.min(34, run * t)
    const g = ctx.createLinearGradient(x - ux * tail, y - uy * tail, x, y)
    g.addColorStop(0, 'rgb(255 154 61 / 0)')
    g.addColorStop(1, '#e8440a')
    ctx.strokeStyle = g
    ctx.lineWidth = 5
    ctx.lineCap = 'round'
    ctx.beginPath()
    ctx.moveTo(x - ux * tail, y - uy * tail)
    ctx.lineTo(x, y)
    ctx.stroke()
    disc(ctx, x, y, 11, 'rgb(255 154 61 / 0.35)')
    disc(ctx, x, y, 5.5, '#e8440a')
    disc(ctx, x, y, 2.2, '#ffe9cc')
  } else if (m.kind.includes('vote')) {
    const s = m.kind.startsWith('pre') ? 5 : 7.5
    ctx.beginPath()
    ctx.moveTo(x, y - s); ctx.lineTo(x + s, y); ctx.lineTo(x, y + s); ctx.lineTo(x - s, y)
    ctx.closePath()
    ctx.lineWidth = 2
    ctx.strokeStyle = '#12181b'
    ctx.fillStyle = m.kind.endsWith('reply') && !m.reject ? '#12181b' : '#eef2f3'
    ctx.fill(); ctx.stroke()
  } else if (m.kind === 'snapshot') {
    ctx.fillStyle = '#1f5673'
    ctx.fillRect(x - 11, y - 11, 22, 22)
    ctx.fillStyle = '#eef2f3'
    for (const d of [-5, 0, 5]) ctx.fillRect(x - 7, y + d - 1, 14, 2)
  } else if (m.kind === 'request' || m.kind === 'answer') {
    disc(ctx, x, y, 9, m.kind === 'answer' && !m.reject ? '#1f5673' : '#12181b')
    disc(ctx, x, y, 3.5, '#eef2f3')
  } else {
    disc(ctx, x, y, m.kind === 'append' ? 3.2 : 2.2, 'rgb(18 24 27 / 0.42)')
  }
  ctx.globalAlpha = 1
}

function disc(ctx: CanvasRenderingContext2D, x: number, y: number, r: number, fill: string) {
  ctx.fillStyle = fill
  ctx.beginPath()
  ctx.arc(x, y, r, 0, 7)
  ctx.fill()
}

export function Legend() {
  const item = 'flex items-center gap-2'
  return (
    <ul className="flex flex-wrap gap-x-5 gap-y-1 text-sm text-soft">
      <li className={item}><i className="size-3 rounded-full bg-hot shadow-[0_0_7px_2px_var(--color-ember)]" />New data</li>
      <li className={item}><i className="size-1.5 rounded-full bg-ink/50" />Heartbeat or reply</li>
      <li className={item}><i className="size-2.5 rotate-45 border-2 border-ink" />Asking for a vote</li>
      <li className={item}><i className="size-2.5 rotate-45 bg-ink" />Vote</li>
      <li className={item}><i className="size-3 bg-steel" />Snapshot</li>
    </ul>
  )
}
