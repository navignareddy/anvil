import type { Verdict } from '../engine/types'
import { clock } from '../engine/story'

const who = (c: number) => (c === 0 ? 'You' : `Client ${c}`)

/** The operations leading up to the first impossible answer. */
export function ViolationView({ v, dark }: { v: Verdict; dark?: boolean }) {
  if (!v.lines?.length) {
    return (
      <ul className="num text-sm">{(v.broken ?? []).slice(0, 4).map((b) => <li key={b} className="py-1">{b}</li>)}</ul>
    )
  }
  return (
    <div className="overflow-x-auto">
      <table className={`w-full text-left text-sm ${dark ? '' : 'min-w-[420px]'}`}>
        <caption className={`pb-2 text-left ${dark ? 'text-white/80' : 'text-soft'}`}>What happened to <span className="num">{v.key}</span></caption>
        <tbody>
          {v.lines.map((l, i) => (
            <tr key={i} className={l.bad ? 'bg-hot-deep font-semibold text-white' : dark ? 'border-b border-white/20' : 'border-b border-line/70'}>
              <td className="num whitespace-nowrap px-2 py-1.5 text-xs">{clock(l.call)}</td>
              <td className="whitespace-nowrap px-2 py-1.5">{who(l.client)}</td>
              <td className="px-2 py-1.5">{l.text}{!l.return && ' (no answer)'}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {!!v.allowed?.length && (
        <p className="mt-2 text-sm">A correct store could only have answered <b className="num font-semibold">{v.allowed.join(' or ')}</b>.</p>
      )}
    </div>
  )
}
