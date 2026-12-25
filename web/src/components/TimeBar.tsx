import { useState } from 'react'
import { SPEEDS, scrub, setPlaying, shareLink, useStore } from '../engine/store'
import { clock } from '../engine/story'
import { useSlowFrame } from '../engine/useSlow'

const MARKS: Record<string, string> = { crash: '#a92f04', partition: '#a92f04', 'link-cut': '#a92f04', leader: '#1f5673' }

export function TimeBar() {
  const f = useSlowFrame()
  const { playing, speed, horizon, tape, story } = useStore()
  const [copied, setCopied] = useState(false)
  if (!f) return null
  const end = Math.max(horizon, f.now, 1)
  const copy = async () => {
    const link = await shareLink()
    try {
      await navigator.clipboard.writeText(link)
      setCopied(true)
      setTimeout(() => setCopied(false), 1800)
    } catch {
      prompt('Copy this replay link:', link)
    }
  }
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
      <button className="btn btn-ink w-28" onClick={() => setPlaying(!playing)}>{playing ? 'Pause' : tape ? 'Play on' : 'Play'}</button>
      <div className="relative min-w-36 flex-1">
        <div className="pointer-events-none absolute inset-x-1.5 top-0 h-2" aria-hidden>
          {story.filter((e) => MARKS[e.kind]).map((e, i) => (
            <i key={i} className="absolute h-2 w-[2px]" style={{ left: `${(e.at / end) * 100}%`, background: MARKS[e.kind] }} />
          ))}
        </div>
        <input type="range" aria-label="Rewind" aria-valuetext={clock(f.now)} min={0} max={end} step={10_000} value={f.now}
          onChange={(e) => void scrub(Number(e.target.value))} />
      </div>
      <span className="num w-20 text-sm" title="Time inside the cluster">{clock(f.now)}</span>
      <div className="flex" role="group" aria-label="Speed">
        {SPEEDS.map((s) => (
          <button key={s.label} aria-pressed={speed === s.value} onClick={() => useStore.setState({ speed: s.value })}
            className={`min-h-10 px-3 text-sm font-semibold ${speed === s.value ? 'bg-ink text-white' : 'bg-sheet hover:bg-white'}`}>{s.label}</button>
        ))}
      </div>
      <button className="btn" onClick={copy}>{copied ? 'Link copied' : 'Copy replay link'}</button>
    </div>
  )
}
