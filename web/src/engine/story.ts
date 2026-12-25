import type { Frame, NodeView, StoryEvent } from './types'
import { MAJORITY, SECOND } from './types'

export const clock = (us: number) => (us / SECOND).toFixed(2) + ' s'
const names = (ids: number[]) => {
  const n = ids.map((i) => 'N' + i)
  return n.length < 2 ? n.join('') : n.slice(0, -1).join(', ') + ' and ' + n[n.length - 1]
}

/** One event in plain words, or null when it is only noise. */
export function tell(e: StoryEvent): { text: string; tone: 'bad' | 'good' | 'plain' } | null {
  const n = 'N' + e.node
  switch (e.kind) {
    case 'crash':
      return { tone: 'bad', text: e.lost ? `${n} lost power. ${e.lost} bytes it had not flushed are gone.` : `${n} went down.` }
    case 'restart': return { tone: 'good', text: `${n} is back and reloaded its log from disk.` }
    case 'election': return { tone: 'plain', text: `${n} hears no leader. It asks for votes in term ${e.term}.` }
    case 'vote': return { tone: 'plain', text: `${n} voted for N${e.peer}.` }
    case 'leader': return { tone: 'good', text: `${n} won a majority and leads term ${e.term}.` }
    case 'stepdown': return { tone: 'plain', text: `${n} stopped leading.` }
    case 'truncate': return { tone: 'plain', text: `${n} threw away entries no majority ever had.` }
    case 'snapshot-sent': return { tone: 'plain', text: `${n} sent N${e.peer} a snapshot, because it fell too far behind.` }
    case 'partition': return { tone: 'bad', text: `The network split. ${names(e.group ?? [])} can't reach the others.` }
    case 'link-cut': return { tone: 'bad', text: `The link between ${n} and N${e.peer} was cut.` }
    case 'link-repaired': return { tone: 'good', text: `The link between ${n} and N${e.peer} works again.` }
    case 'heal': return { tone: 'good', text: 'The network is whole again.' }
    case 'slow-on': return { tone: 'bad', text: `${n} has a slow connection now.` }
    case 'slow-off': return { tone: 'good', text: `${n} is back to normal speed.` }
  }
  return null
}

const reach = (n: NodeView, all: NodeView[]) =>
  all.filter((o) => o.up && (o.id === n.id || (!n.cut.includes(o.id) && !o.cut.includes(n.id)))).length

export interface Health { title: string; detail: string; canWrite: boolean; leader?: number; term: number }

/** The one sentence that says how the cluster is doing. */
export function health(f: Frame): Health {
  const up = f.nodes.filter((n) => n.up)
  const term = Math.max(0, ...up.map((n) => n.term))
  const down = f.nodes.length - up.length
  const leaders = up.filter((n) => n.role === 'leader').sort((a, b) => b.term - a.term)
  const real = leaders.find((l) => reach(l, f.nodes) >= MAJORITY)
  const fake = leaders.find((l) => l !== real)

  if (down >= MAJORITY) {
    return { term, canWrite: false, title: down === 5 ? 'Every server is down.' : `${down} of 5 servers are down.`,
      detail: 'No majority, so no write can be confirmed. Nothing confirmed is forgotten either: it is on the disks.' }
  }
  if (real && fake) {
    return { term, canWrite: true, leader: real.id, title: `N${fake.id} thinks it still leads.`,
      detail: `It is cut off and can't confirm anything. N${real.id} is the real leader now.` }
  }
  if (real) {
    const cutOff = up.filter((n) => n !== real && (real.cut.includes(n.id) || n.cut.includes(real.id))).length
    const have = 5 - down - cutOff
    return { term, canWrite: true, leader: real.id, title: `N${real.id} leads.`,
      detail: have === 5 ? 'A write is confirmed once three of the five servers have it on disk.'
        : `It can reach ${have} of 5 servers. That is still a majority, so writes go on.` }
  }
  if (fake) {
    return { term, canWrite: false, title: `N${fake.id} lost its majority.`,
      detail: 'It will step down in a moment, because it can no longer confirm anything.' }
  }
  if (!up.some((n) => reach(n, f.nodes) >= MAJORITY)) {
    return { term, canWrite: false, title: 'No group is large enough.',
      detail: 'Three servers must be able to talk to each other before anyone may lead.' }
  }
  const cand = up.find((n) => n.role === 'candidate' || n.role === 'pre-candidate')
  return { term, canWrite: false, title: 'No leader right now.',
    detail: cand ? `N${cand.id} is asking the others for their votes.` : 'The servers wait a moment, then one of them asks for votes.' }
}
