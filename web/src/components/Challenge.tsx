import { useEffect, useState } from 'react'
import { act, checkHistory, restartCluster, useStore } from '../engine/store'
import type { UserOp, Verdict } from '../engine/types'
import { ViolationView } from './Violation'

const CARTS = [
  ['cart:sam', '2 shoes'], ['cart:ada', '1 kettle'], ['cart:lin', '3 lamps'], ['cart:raj', '1 tent'], ['cart:eve', '4 mugs'],
] as const

type Phase = 'idle' | 'saving' | 'attack' | 'checking' | 'done'

/** Waits until the frame satisfies a condition. */
export const until = (ok: () => boolean) =>
  new Promise<void>((resolve) => {
    if (ok()) return resolve()
    const off = useStore.subscribe(() => { if (ok()) { off(); resolve() } })
  })

const user = () => useStore.getState().frame?.user ?? []
const settled = (n: number) => () => user().length >= n && user().every((o) => o.state !== 'waiting')

export function Challenge({ onClose }: { onClose: () => void }) {
  const [phase, setPhase] = useState<Phase>('idle')
  const [noFlush, setNoFlush] = useState(false)
  const [verdict, setVerdict] = useState<Verdict | null>(null)
  const [reads, setReads] = useState<UserOp[]>([])
  const seed = useStore((s) => s.setup.seed)
  const [mySeed, setMySeed] = useState<number | null>(null)

  // Starting another cluster from elsewhere ends the challenge.
  useEffect(() => { if (mySeed !== null && seed !== mySeed) onClose() }, [seed, mySeed, onClose])

  const begin = async (skip: boolean) => {
    setMySeed(null)
    setNoFlush(skip)
    setVerdict(null)
    setPhase('saving')
    await restartCluster(skip ? 'skip-flush' : undefined)
    setMySeed(useStore.getState().setup.seed)
    const speed = useStore.getState().speed
    useStore.setState({ speed: 1 })
    await until(() => useStore.getState().frame!.nodes.some((n) => n.role === 'leader'))
    for (const [key, value] of CARTS) await act({ do: 'put', key, value })
    await until(settled(CARTS.length))
    useStore.setState({ speed: speed === 1 ? 1 / 8 : speed })
    setPhase('attack')
  }

  const finish = async () => {
    setPhase('checking')
    const speed = useStore.getState().speed
    useStore.setState({ speed: 1, playing: true })
    await act({ do: 'restore' })
    await until(settled(0))
    const before = user().length
    for (const [key] of CARTS) await act({ do: 'get', key })
    await until(() => user().length >= before && user().slice(-CARTS.length).every((o, i) => o.op === 'get' && o.key === CARTS[i][0] && o.state !== 'waiting'))
    setReads(user().slice(-CARTS.length))
    setVerdict(await checkHistory())
    useStore.setState({ speed })
    setPhase('done')
  }

  const lost = CARTS.filter(([, v], i) => reads[i]?.answer !== v)
  return (
    <section aria-labelledby="challenge" className="bg-ink p-5 text-white">
      <div className="flex items-start justify-between gap-4">
        <h2 id="challenge" className="text-3xl">
          {phase !== 'done' ? 'Can you lose a saved cart?' : lost.length ? `You lost ${lost.length === 1 ? 'a cart' : lost.length + ' carts'}.` : 'All five carts survived.'}
        </h2>
        <button className="link shrink-0 text-sm" onClick={onClose}>Close</button>
      </div>
      {phase === 'idle' && (
        <>
          <p className="mt-2 max-w-prose text-white/80">Five carts get saved and confirmed. Then the cluster is yours to wreck: kill servers, cut links, pull every plug. When you are done, every cart is read back and the whole history is checked.</p>
          <div className="mt-4 flex flex-wrap gap-2">
            <button className="btn" onClick={() => void begin(false)}>Start</button>
            <button className="btn btn-hot" onClick={() => void begin(true)}>Start with disk flushes off</button>
          </div>
        </>
      )}
      {phase === 'saving' && <p className="mt-2 text-white/80">Saving five carts…</p>}
      {(phase === 'attack' || phase === 'checking') && (
        <>
          <p className="mt-2 max-w-prose text-white/80">
            {phase === 'checking' ? 'Power is back. Reading every cart and checking the history…'
              : noFlush ? 'All five are "confirmed", but the servers skipped the disk flush. Try "Pull every plug".'
              : 'All five are confirmed. Break anything you like.'}
          </p>
          <ul className="num mt-3 flex flex-wrap gap-2 text-sm">
            {CARTS.map(([k, v]) => <li key={k} className="bg-white/12 px-2 py-1">{k} = {v}</li>)}
          </ul>
          <button className="btn mt-4" disabled={phase === 'checking'} onClick={() => void finish()}>Check my carts</button>
        </>
      )}
      {phase === 'done' && verdict && (
        <>
          <ul className="num mt-3 flex flex-wrap gap-2 text-sm">
            {CARTS.map(([k, v], i) => {
              const ok = reads[i]?.answer === v
              return <li key={k} className={`px-2 py-1 ${ok ? 'bg-white/12' : 'bg-hot-deep'}`}>{k} = {ok ? v : reads[i]?.state === 'unknown' ? 'no answer' : reads[i]?.found ? reads[i].answer : 'gone'}</li>
            })}
          </ul>
          <p className="mt-3 max-w-prose text-white/80">
            {verdict.linearizable
              ? `Porcupine checked ${verdict.confirmed} operations. Every answer fits a single server that never failed.`
              : 'Porcupine agrees: this history is impossible for a correct store.'}
            {!lost.length && noFlush && ' You got lucky this time. Pull every plug right after the start.'}
          </p>
          {verdict.lines && <div className="mt-3"><ViolationView v={verdict} dark /></div>}
          <div className="mt-4 flex flex-wrap gap-2">
            <button className="btn" onClick={() => void begin(false)}>Try again</button>
            <button className="btn btn-hot" onClick={() => void begin(true)}>Try with disk flushes off</button>
          </div>
        </>
      )}
    </section>
  )
}
