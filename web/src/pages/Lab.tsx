import { useEffect, useRef, useState } from 'react'
import { ViolationView } from '../components/Violation'
import { go, load } from '../engine/store'
import type { LabResult, Rule } from '../engine/types'
import { SECOND } from '../engine/types'
import { Engine } from '../engine/worker'

const RULES: { id: Rule; name: string; on: string; off: string }[] = [
  { id: 'skip-flush', name: 'Flush to disk before confirming', on: 'A server says "I have it" only after the disk does.', off: 'Servers confirm from memory. A power cut can take confirmed writes with it.' },
  { id: 'stale-reads', name: 'Ask a majority before reading', on: 'A leader checks that it still leads before it answers.', off: 'A cut-off leader answers from memory and hands out old data.' },
  { id: 'skip-dedup', name: 'Remember request IDs', on: 'A retried write is recognised and applied once.', off: 'A slow retry lands later and overwrites newer data.' },
  { id: 'skip-vote-check', name: 'Refuse outdated candidates', on: 'Only a server with every confirmed write can win.', off: 'A server that missed writes can lead, and erase them for everyone.' },
]
const RUNS = 200

export function Lab() {
  const [off, setOff] = useState<Rule | null>('stale-reads')
  const [results, setResults] = useState<(LabResult | undefined)[]>([])
  const [ran, setRan] = useState<Rule | null>(null)
  const [state, setState] = useState<'idle' | 'running' | 'done'>('idle')
  const [error, setError] = useState<string | null>(null)
  const [undecided, setUndecided] = useState(0)
  const [first, setFirst] = useState(1)
  const job = useRef(0)
  const pool = useRef<Engine[]>([])
  useEffect(() => () => { job.current++; pool.current.forEach((e) => e.stop()); pool.current = [] }, [])

  const run = async () => {
    const mine = ++job.current
    const start = 1 + Math.floor(Math.random() * 1e6)
    setFirst(start); setState('running'); setRan(off); setError(null); setUndecided(0)
    const out: (LabResult | undefined)[] = Array(RUNS).fill(undefined)
    setResults(out)
    if (!pool.current.length) {
      const n = Math.max(1, Math.min(6, (navigator.hardwareConcurrency || 4) - 1))
      pool.current = Array.from({ length: n }, () => new Engine())
    }
    let next = 0
    try {
      await Promise.all(pool.current.map(async (e) => {
        while (next < RUNS && mine === job.current) {
          const i = next++
          // A few histories take the checker forever. Leave those undecided.
          const r = await e.callWithin<LabResult>(10_000, 'lab', { seed: start + i, break: off ?? '' })
          if (mine !== job.current) return
          if (!r || r.verdict.timedOut) { setUndecided((u) => u + 1); continue }
          out[i] = r
          setResults([...out])
        }
      }))
      if (mine === job.current) setState('done')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      setState('idle')
    }
  }

  const done = results.filter(Boolean) as LabResult[]
  const failed = done.filter((r) => !r.passed)
  const example = failed.find((r) => r.verdict.lines?.length) ?? failed[0]
  const ops = done.reduce((s, r) => s + r.verdict.confirmed, 0)

  const watch = () => {
    if (!example) return
    const bad = example.verdict.lines?.at(-1)
    const until = Math.max(0, Math.round((bad ? bad.return : 4 * SECOND) - 0.7 * SECOND))
    void load({ setup: { seed: example.seed, lab: true, break: ran ?? undefined }, actions: [], until }, { playing: true, speed: 1 / 30 })
    go('console')
  }

  return (
    <div className="grid gap-x-12 gap-y-8 lg:grid-cols-[minmax(0,5fr)_minmax(0,7fr)]">
      <div>
        <h1 className="text-6xl !font-black">Would the tests notice?</h1>
        <p className="mt-3 max-w-[52ch] text-[17px] text-soft">
          Passing tests mean little if they can't fail. Take away one safety rule, then throw 200 random disasters at the cluster. The checker should find an answer no correct store could give.
        </p>
        <fieldset className="mt-6">
          <legend className="mb-1 font-semibold">Safety rules</legend>
          {RULES.map((r) => {
            const on = off !== r.id
            return (
              <label key={r.id} className="grid cursor-pointer grid-cols-[52px_1fr] gap-4 border-t border-line py-3">
                <input type="checkbox" role="switch" checked={on} disabled={state === 'running'} className="peer sr-only"
                  onChange={() => { setOff(on ? r.id : null); setResults([]); setState('idle') }} />
                <span aria-hidden className={`mt-0.5 flex h-7 w-[52px] items-center p-1 transition-colors peer-focus-visible:outline-3 peer-focus-visible:outline-steel ${on ? 'justify-end bg-steel' : 'justify-start bg-hot-deep'}`}>
                  <i className="h-5 w-5 bg-white" />
                </span>
                <span>
                  <b className="font-semibold">{r.name}</b>{!on && <b className="font-semibold text-hot-deep"> is off</b>}
                  <span className="block text-sm text-soft">{on ? r.on : r.off}</span>
                </span>
              </label>
            )
          })}
        </fieldset>
        <button className="btn btn-ink mt-4 !px-6" disabled={state === 'running'} onClick={() => void run()}>
          {state === 'running' ? `Running… ${done.length + undecided} of ${RUNS}` : `Run ${RUNS} disasters`}
        </button>
        <p className="mt-3 max-w-[52ch] text-sm text-soft">Each run is 12 seconds of crashes, cut links, lost messages and full blackouts, simulated in your browser by the same Go code the real servers run.</p>
        {error && <p role="alert" className="mt-3 text-hot-deep">{error}</p>}
      </div>

      <div className="min-w-0">
        <div className="grid grid-cols-[repeat(20,minmax(0,1fr))] gap-1" role="img"
          aria-label={`${done.length} runs finished, ${failed.length} broke a promise`}>
          {Array.from({ length: RUNS }, (_, i) => {
            const r = results[i]
            return <i key={i} title={r ? `Seed ${r.seed}: ${r.passed ? 'correct' : 'broken'}, ${r.crashes} crashes` : undefined}
              className={`aspect-square ${!r ? 'bg-pit' : r.passed ? 'bg-steel' : 'cell-hot'}`} />
          })}
        </div>
        <div className="mt-2 flex gap-5 text-sm text-soft">
          <span className="flex items-center gap-2"><i className="size-3 bg-steel" />Every answer was correct</span>
          <span className="flex items-center gap-2"><i className="cell-hot size-3" />A promise was broken</span>
          {undecided > 0 && <span className="flex items-center gap-2"><i className="size-3 bg-pit" />{undecided} took too long to judge</span>}
        </div>
        <div className="mt-6" aria-live="polite">
          {state === 'done' && !failed.length && (
            <>
              <h2 className="text-4xl">{ran ? 'It slipped through this time.' : 'No promise was broken.'}</h2>
              <p className="mt-2 max-w-[60ch] text-soft">
                {ran ? 'These 200 seeds never hit the right moment. Run another 200.'
                  : `${ops.toLocaleString('en-US')} operations checked, seeds ${first} to ${first + RUNS - 1}. Now switch a rule off and run it again.`}
              </p>
            </>
          )}
          {state === 'done' && example && (
            <>
              <h2 className="text-4xl">Caught in {failed.length} of {RUNS} runs.</h2>
              <p className="mb-4 mt-2 max-w-[60ch] text-soft">
                {example.verdict.lines?.length ? `Seed ${example.seed} shows it best. The last line is an answer that can't be true.` : `Seed ${example.seed} broke a rule inside the cluster.`}
              </p>
              <ViolationView v={example.verdict} />
              <button className="btn btn-ink mt-4" onClick={watch}>Watch seed {example.seed} go wrong</button>
            </>
          )}
        </div>
      </div>
    </div>
  )
}
