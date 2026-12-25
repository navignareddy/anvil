import { AnimatePresence, motion } from 'motion/react'
import { useCallback, useState } from 'react'
import { Challenge } from '../components/Challenge'
import { Ledger } from '../components/Ledger'
import { StoryLog, TryIt } from '../components/Rail'
import { Legend, Stage } from '../components/Stage'
import { TimeBar } from '../components/TimeBar'
import { act, leaderOf, restartCluster, useStore } from '../engine/store'
import { health } from '../engine/story'
import { useSlowFrame } from '../engine/useSlow'

const RULES: Record<string, string> = {
  'skip-flush': 'Disk flushes are off in this cluster.',
  'stale-reads': 'Leaders answer reads without checking in this cluster.',
  'skip-dedup': 'Retried writes apply twice in this cluster.',
  'skip-vote-check': 'Servers vote for outdated candidates in this cluster.',
}

export function Console({ caption, onStop }: { caption: string | null; onStop: () => void }) {
  const [challenge, setChallenge] = useState(false)
  const close = useCallback(() => setChallenge(false), [])
  const { mode, setup, error, connected, tape } = useStore()
  return (
    <div className="grid gap-x-8 gap-y-6 lg:grid-cols-[minmax(0,1fr)_340px]">
      <div className="min-w-0">
        {setup.break && mode === 'private' && (
          <div className="mb-3 flex flex-wrap items-center justify-between gap-3 bg-hot-deep px-4 py-2 font-semibold text-white">
            {RULES[setup.break]}{setup.lab && ' It is replaying a random chaos run.'}
            <button className="link text-sm" onClick={() => void restartCluster()}>Start a correct cluster</button>
          </div>
        )}
        {error && <p role="alert" className="mb-3 bg-hot-deep px-4 py-2 text-white">{error}</p>}
        {mode === 'live' && !connected && <p role="status" className="mb-3 bg-ink px-4 py-2 text-white">The live cluster is not answering. Trying again…</p>}
        <div className="stage px-5 pb-4 pt-5">
          <Headline />
          <div className="relative -mt-2">
            <Stage />
            <AnimatePresence>
              {caption && (
                <motion.div key="cap" initial={{ opacity: 0, y: 12 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0 }}
                  className="absolute inset-x-0 bottom-0 z-10 mx-auto flex max-w-2xl items-start gap-4 bg-ink px-5 py-4 text-white" role="status">
                  <p className="flex-1 text-lg leading-snug">{caption}</p>
                  <button className="link shrink-0 text-sm" onClick={onStop}>Stop</button>
                </motion.div>
              )}
            </AnimatePresence>
          </div>
          <div className="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-1">
            {mode === 'private' ? <Legend /> : <p className="text-sm text-soft">Moving dashes show how busy each link is.</p>}
            <p className="text-sm font-medium">Select a server, or drag across links to cut them.</p>
          </div>
        </div>
        <Breakers />
        {mode === 'private' && <div className="mt-4"><TimeBar /></div>}
        {tape && <p className="mt-2 text-sm text-soft">You are looking at the past. Press "Play on" to continue from here. What came after will be replaced.</p>}
      </div>

      <aside className="flex min-w-0 flex-col gap-6">
        {mode === 'private' && !challenge && (
          <button className="btn btn-ink !min-h-14 font-stamp !text-2xl !font-extrabold" onClick={() => setChallenge(true)}>Can you lose a cart?</button>
        )}
        {challenge && <Challenge onClose={close} />}
        <TryIt />
        <StoryLog />
      </aside>
      <div className="min-w-0 lg:col-span-2"><Ledger /></div>
    </div>
  )
}

function Headline() {
  const f = useSlowFrame()
  if (!f) return <div className="h-24" aria-busy><h1 className="text-5xl">Heating up…</h1></div>
  const h = health(f)
  return (
    <div className="min-h-24" aria-live="polite">
      <h1 className="text-[clamp(2.4rem,5vw,3.9rem)] !font-black">{h.title}</h1>
      <p className="mt-1.5 max-w-[56ch] text-[17px] text-soft">{h.detail}</p>
    </div>
  )
}

function Breakers() {
  const f = useSlowFrame()
  const mode = useStore((s) => s.mode)
  const leader = leaderOf(f)
  const hurt = !!f?.nodes.some((n) => !n.up || n.slow || n.cut.length)
  const split = () => {
    // Take a server that is already down along, so the other side can go on.
    const l = leader?.id ?? 1
    const mate = f?.nodes.find((n) => !n.up)?.id ?? (l % 5) + 1
    void act({ do: 'isolate', group: [l, mate] })
  }
  return (
    <div className="mt-3 flex flex-wrap items-center gap-2">
      <button className="btn btn-hot" disabled={!leader} onClick={() => leader && void act({ do: 'kill', node: leader.id })}>Kill the leader</button>
      <button className="btn btn-hot" onClick={split}>Split the network</button>
      <button className="btn btn-hot" onClick={() => void act({ do: 'blackout' })}>Pull every plug</button>
      <button className="btn" disabled={!hurt} onClick={() => void act({ do: 'restore' })}>Repair everything</button>
      {mode === 'private' && <button className="btn sm:ml-auto" onClick={() => void restartCluster()}>New cluster</button>}
    </div>
  )
}
