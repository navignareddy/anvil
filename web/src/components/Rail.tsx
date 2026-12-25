import { AnimatePresence, motion } from 'motion/react'
import { useState } from 'react'
import { act, useStore } from '../engine/store'
import { clock, tell } from '../engine/story'
import type { UserOp } from '../engine/types'
import { useSlowFrame } from '../engine/useSlow'

export function TryIt() {
  const [key, setKey] = useState('cart:sam')
  const [value, setValue] = useState('2 shoes')
  const f = useSlowFrame()
  const ops = (f?.user ?? []).slice(-4).reverse()
  const ok = key.trim() !== ''
  return (
    <section aria-labelledby="try">
      <h2 id="try" className="mb-3 text-2xl">Save something</h2>
      <form className="grid grid-cols-2 gap-2" onSubmit={(e) => { e.preventDefault(); if (ok) void act({ do: 'put', key: key.trim(), value }) }}>
        <label className="text-sm font-medium">Key
          <input className="field mt-1" value={key} maxLength={64} onChange={(e) => setKey(e.target.value)} />
        </label>
        <label className="text-sm font-medium">Value
          <input className="field mt-1" value={value} maxLength={120} onChange={(e) => setValue(e.target.value)} />
        </label>
        <div className="col-span-2 flex gap-2">
          <button className="btn btn-ink flex-1" disabled={!ok}>Save</button>
          <button type="button" className="btn flex-1" disabled={!ok} onClick={() => void act({ do: 'get', key: key.trim() })}>Read</button>
          <button type="button" className="btn" disabled={!ok} onClick={() => void act({ do: 'delete', key: key.trim() })}>Delete</button>
        </div>
      </form>
      <ul className="mt-3 min-h-[5.5rem] text-sm" aria-live="polite">
        {ops.length === 0 && <li className="text-soft">Your saves and reads show up here, with what the cluster promised.</li>}
        <AnimatePresence initial={false}>
          {ops.map((o) => (
            <motion.li key={o.n} layout initial={{ opacity: 0, y: -8 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0 }}
              className="flex gap-2 border-b border-line/60 py-1.5">
              <i className={`mt-1.5 size-2.5 shrink-0 ${o.state === 'ok' ? 'bg-steel' : o.state === 'waiting' ? 'cell-hot animate-pulse' : 'border-2 border-ink'}`} />
              <Outcome o={o} />
            </motion.li>
          ))}
        </AnimatePresence>
      </ul>
    </section>
  )
}

function Outcome({ o }: { o: UserOp }) {
  const what = o.op === 'put' ? <>Save <b className="num font-medium">{o.key} = {o.value}</b></>
    : <>{o.op === 'get' ? 'Read' : 'Delete'} <b className="num font-medium">{o.key}</b></>
  let result
  if (o.state === 'waiting') result = o.attempt > 1 ? `waiting for a majority, try ${o.attempt}` : 'on its way'
  else if (o.state === 'unknown') result = 'no answer. It may or may not have happened.'
  else if (o.op === 'get') result = o.found ? <>got <b className="num font-medium">{o.answer}</b></> : 'nothing saved there'
  else if (o.op === 'delete') result = o.found ? 'confirmed' : 'there was nothing to delete'
  else result = `confirmed in ${Math.round(o.took / 1000)} ms`
  return <span className="min-w-0 break-words">{what}<br /><span className="text-soft">{result}</span></span>
}

export function StoryLog() {
  const story = useStore((s) => s.story)
  const lines = story.map((e, i) => ({ i, e, t: tell(e) })).filter((l) => l.t).slice(-40).reverse()
  return (
    <section aria-labelledby="story" className="flex min-h-0 flex-1 flex-col">
      <h2 id="story" className="mb-2 text-2xl">What just happened</h2>
      <ol className="max-h-72 min-h-40 flex-1 overflow-y-auto pr-1 text-sm lg:max-h-none lg:basis-0" tabIndex={0}>
        {lines.map(({ i, e, t }) => (
          <li key={i} className="grid grid-cols-[4.2rem_1fr] gap-2 border-b border-line/60 py-1.5">
            <span className="num text-xs leading-5 text-soft">{clock(e.at)}</span>
            <span className={t!.tone === 'plain' ? '' : 'font-semibold'}>
              {t!.tone === 'bad' && <span className="text-hot-deep" aria-hidden>▼ </span>}
              {t!.tone === 'good' && <span className="text-steel" aria-hidden>▲ </span>}
              {t!.text}
            </span>
          </li>
        ))}
      </ol>
    </section>
  )
}
