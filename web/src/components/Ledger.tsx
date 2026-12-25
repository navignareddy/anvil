import { termColor, termText } from '../engine/terms'
import { useSlowFrame } from '../engine/useSlow'

/** Every server's log, lined up by position. Hot cells are not confirmed yet. */
export function Ledger() {
  const f = useSlowFrame(90)
  if (!f) return <div className="h-52" />
  const last = Math.max(1, ...f.nodes.map((n) => n.last))
  const cols = 18
  const first = Math.max(1, last - cols + 1)
  const idx = Array.from({ length: cols }, (_, i) => first + i)
  return (
    <section aria-labelledby="ledger">
      <div className="mb-2 flex flex-wrap items-baseline justify-between gap-x-6 gap-y-1">
        <h2 id="ledger" className="text-2xl">What each disk holds</h2>
        <ul className="flex flex-wrap items-center gap-x-5 text-sm text-soft">
          <li className="flex items-center gap-2"><i className="cell-hot size-3" />Not confirmed yet</li>
          <li className="flex items-center gap-2">
            <span className="flex">{[1, 2, 3, 4].map((t) => <i key={t} className="size-3" style={{ background: termColor(t) }} />)}</span>
            Confirmed, colored by term
          </li>
          <li className="flex items-center gap-2"><i className="size-3 bg-pit" />In a snapshot or not stored here</li>
        </ul>
      </div>
      <div className="overflow-x-auto">
        <div className="grid min-w-[640px] gap-[3px]" style={{ gridTemplateColumns: `44px repeat(${cols}, minmax(0, 1fr))` }}>
          {f.nodes.map((n) => {
            const byIndex = new Map(n.log.map((s) => [s.i, s]))
            return [
              <div key={`n${n.id}`} className="font-stamp flex items-center text-xl font-extrabold" style={{ opacity: n.up ? 1 : 0.45 }}>N{n.id}</div>,
              ...idx.map((i) => {
                const s = byIndex.get(i)
                if (!n.up || !s) {
                  const old = n.up && i <= n.commit
                  return <div key={`${n.id}-${i}`} className={`h-7 ${old ? 'bg-pit' : 'border border-line/50'}`} />
                }
                const hot = i > n.commit
                return (
                  <div key={`${n.id}-${i}`} title={`Entry ${i}, term ${s.t}: ${s.l}${hot ? ' (not confirmed)' : ''}`}
                    className={`cell num flex h-7 items-center justify-center text-[13px] ${hot ? 'cell-hot' : ''}`}
                    style={{ background: termColor(s.t), color: termText(s.t) }}>
                    {s.t}
                  </div>
                )
              }),
            ]
          })}
          <div />
          {idx.map((i) => <div key={i} className="num text-center text-[11px] text-soft">{i % 3 === 0 ? i : ''}</div>)}
        </div>
      </div>
    </section>
  )
}
