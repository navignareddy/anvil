import { until } from '../components/Challenge'
import { act, leaderOf, restartCluster, setPlaying, useStore } from '../engine/store'

const frame = () => useStore.getState().frame!
const op = () => frame().user.at(-1)
const lead = () => leaderOf(frame())!.id
const have = (n: number) => () => frame().user.length >= n && frame().user.every((o) => o.state !== 'waiting')
const agreed = () => {
  const l = leaderOf(frame())
  return !!l && frame().nodes.every((n) => n.up && n.term === l.term && n.commit >= l.commit - 1)
}

type Say = (text: string) => Promise<void>
export interface Scene { id: string; promise: string; why: string; run: (say: Say) => Promise<void> }

export const SCENES: Scene[] = [
  {
    id: 'failover',
    promise: 'A dead leader is replaced in a fraction of a second',
    why: 'Followers expect a heartbeat every 50 ms. When it stops, one of them asks for votes. Three votes out of five make a leader, and there can only be one majority.',
    run: async (say) => {
      await act({ do: 'put', key: 'cart:sam', value: '2 shoes' })
      await say('Sam saves a cart. The leader sends it to the others as sparks.')
      await until(have(1))
      const old = lead()
      await say(`Three disks have it, so it is confirmed. Now N${old}, the leader, loses power.`)
      await act({ do: 'kill', node: old })
      await until(() => { const l = leaderOf(frame()); return !!l && l.id !== old })
      await say(`N${lead()} noticed the silence, asked for votes and won.`)
      await act({ do: 'get', key: 'cart:sam' })
      await until(have(2))
      await say(`Sam reads the cart back: "${op()?.answer}". Nothing was lost.`)
      await act({ do: 'restart', node: old })
      await until(agreed)
      await say(`N${old} is back as a follower and has copied what it missed.`)
    },
  },
  {
    id: 'stale',
    promise: 'A cut-off leader cannot lie',
    why: 'Before answering a read, a leader asks a majority "am I still the leader?". Without that check (Raft calls it ReadIndex) a cut-off leader would hand out old data.',
    run: async (say) => {
      const old = lead()
      await say(`N${old} leads. Now its network goes away, but it keeps running.`)
      await act({ do: 'isolate', group: [old] })
      await act({ do: 'put', key: 'cart:raj', value: '1 tent' })
      await say(`N${old} still believes it leads. Raj saves a cart there. Look at its row below: the new entry stays hot, because no majority has it.`)
      await until(() => { const l = leaderOf(frame()); return !!l && l.id !== old })
      await say(`The other side elected N${lead()}. N${old} can't confirm a write or answer a read, so nobody gets stale data. Raj's save was retried on N${lead()}.`)
      await act({ do: 'heal' })
      await until(agreed)
      await say(`The network is back. N${old} threw away its unconfirmed entries and follows N${lead()}.`)
    },
  },
  {
    id: 'minority',
    promise: 'With three servers down, it refuses instead of guessing',
    why: 'Two servers cannot know what the other three have promised. Waiting is the only honest answer. This is the price of never losing a confirmed write.',
    run: async (say) => {
      const l = lead()
      const down = [l, (l % 5) + 1, ((l + 1) % 5) + 1]
      await say('Three of five servers are about to lose power.')
      for (const node of down) await act({ do: 'kill', node })
      await act({ do: 'put', key: 'cart:ada', value: '1 kettle' })
      await say('Ada tries to save a cart. The two survivors can\'t form a majority, so the save waits.')
      await act({ do: 'restart', node: down[2] })
      await until(have(1))
      await say(op()?.state === 'ok' ? 'One server returned. Three can agree again, and Ada\'s save is confirmed.' : 'One server returned, so new saves work again. Ada was told the first one may not have happened.')
      await act({ do: 'restore' })
      await until(agreed)
      await say('Everyone is back and up to date.')
    },
  },
  {
    id: 'blackout',
    promise: 'Confirmed means on disk',
    why: 'Each server flushes its log to disk before it says "I have it". A server that confirms from memory is faster, and wrong the first time the power fails.',
    run: async (say) => {
      await act({ do: 'put', key: 'cart:lin', value: '3 lamps' })
      await until(have(1))
      await say('Lin\'s cart is confirmed. Now the whole building loses power.')
      await act({ do: 'blackout' })
      await say('All five servers are off. Their memory is empty. Only the disks are left.')
      await act({ do: 'restore' })
      await until(() => frame().nodes.every((n) => n.up) && !!leaderOf(frame()))
      await act({ do: 'get', key: 'cart:lin' })
      await until(have(2))
      await say(`Power is back, and so is the cart: "${op()?.answer}".`)
    },
  },
]

/** Plays a scene on a fresh cluster. Resolves early when another one starts. */
let playing = 0
export async function play(scene: Scene, caption: (text: string | null) => void) {
  const mine = ++playing
  const stopped = () => mine !== playing
  await restartCluster()
  setPlaying(true)
  useStore.setState({ speed: 1 / 8 })
  await until(agreed)
  const seed = useStore.getState().setup.seed
  const gone = () => stopped() || useStore.getState().setup.seed !== seed
  const end = new Error('stopped')
  try {
    await scene.run(async (text) => {
      if (gone()) throw end
      caption(text)
      await new Promise((r) => setTimeout(r, 2200 + text.length * 32))
      if (gone()) throw end
    })
  } catch (e) {
    if (e !== end) throw e
  }
  if (!stopped()) caption(null)
}

export const stopScene = () => { playing++ }
