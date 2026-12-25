import { create } from 'zustand'
import type { Action, Frame, Recording, Rule, Setup, StoryEvent, Verdict } from './types'
import { SECOND } from './types'
import { Engine } from './worker'

export type Page = 'console' | 'lab' | 'evidence' | 'how'

export const SPEEDS = [
  { value: 1 / 30, label: 'Slow motion' },
  { value: 1 / 8, label: 'Easy to follow' },
  { value: 1, label: 'Real time' },
] as const

interface State {
  page: Page
  mode: 'private' | 'live'
  liveAvailable: boolean
  connected: boolean
  error: string | null
  frame: Frame | null
  story: StoryEvent[]
  setup: Setup
  playing: boolean
  speed: number
  /** The furthest point reached, so that a rewound run can go forward again. */
  horizon: number
  /** Set while the visitor looks at the past. */
  tape: Recording | null
}

const newSeed = () => 1 + Math.floor(Math.random() * 1_000_000)

export const useStore = create<State>(() => ({
  page: 'console', mode: 'private', liveAvailable: false, connected: true, error: null,
  frame: null, story: [], setup: { seed: newSeed() },
  playing: true, speed: 1 / 8, horizon: 0, tape: null,
}))

const set = useStore.setState
const get = useStore.getState

// ---- the private cluster ----

let engine: Engine | null = null
let busy = false
let owed = 0 // virtual microseconds not yet simulated
let last = 0
let generation = 0 // frames from before a rewind are ignored

const sim = () => (engine ??= new Engine())

function show(f: Frame) {
  const story = f.storyFrom === 0 ? f.story : f.story.length ? [...get().story, ...f.story] : get().story
  set((s) => ({ frame: f, story, horizon: Math.max(s.horizon, f.now) }))
}

function fail(e: unknown) {
  set({ error: e instanceof Error ? e.message : String(e), playing: false })
}

async function pull(to: number, storyFrom: number) {
  const g = generation
  const f = await sim().call<Frame>('frame', { to: Math.round(to), storyFrom, tail: 26 })
  if (g === generation) show(f)
}

function loop(now: number) {
  const s = get()
  const dt = Math.min(now - last, 100)
  last = now
  if (s.mode === 'private' && s.playing && s.frame && (s.page === 'console' || s.frame.now < SECOND)) {
    owed += dt * 1000 * s.speed
    if (!busy) {
      busy = true
      const to = s.frame.now + owed
      owed = 0
      pull(to, s.story.length).catch(fail).finally(() => { busy = false })
    }
  }
  requestAnimationFrame(loop)
}

export async function load(rec: Recording, opts: Partial<Pick<State, 'playing' | 'speed' | 'tape' | 'horizon'>> = {}) {
  generation++
  owed = 0
  try {
    await sim().call('load', rec)
    set({ setup: rec.setup, story: [], error: null, horizon: rec.until, tape: null, ...opts })
    await pull(rec.until, 0)
  } catch (e) {
    fail(e)
  }
}

/** Starts a new cluster and lets it elect its first leader off stage. */
export const restartCluster = (rule?: Rule) =>
  load({ setup: { seed: newSeed(), break: rule }, actions: [], until: 0.9 * SECOND }, { playing: true })

export const recording = () => sim().call<Recording>('recording')
export const checkHistory = () => sim().call<Verdict>('check')

let scrubbing: Recording | null = null
let scrubTo: number | null = null

/** Shows the cluster as it was at time t. Playing from there starts a new branch. */
export async function scrub(t: number) {
  scrubTo = t
  if (scrubbing) return // the running call picks up the newest position
  scrubbing = get().tape ?? (await recording())
  const tape = scrubbing
  while (scrubTo !== null) {
    const until = Math.round(Math.max(0, Math.min(scrubTo, tape.until)))
    scrubTo = null
    await load(
      { ...tape, actions: tape.actions.filter((a) => a.at! <= until), until },
      { playing: false, tape, horizon: tape.until },
    )
  }
  scrubbing = null
}

export function setPlaying(playing: boolean) {
  const s = get()
  // Continuing from the past forgets the old future.
  if (playing && s.tape && s.frame) set({ playing, tape: null, horizon: s.frame.now })
  else set({ playing })
}

// ---- the live cluster ----

let socket: WebSocket | null = null

function connectLive() {
  socket?.close()
  const ws = new WebSocket(new URL('events', document.baseURI.replace(/^http/, 'ws')))
  socket = ws
  ws.onopen = () => set({ connected: true, story: [], frame: null })
  ws.onmessage = (e) => { if (socket === ws) show(JSON.parse(e.data)) }
  ws.onclose = () => {
    if (socket !== ws) return
    set({ connected: false })
    setTimeout(() => get().mode === 'live' && connectLive(), 1000)
  }
}

export function setMode(mode: State['mode']) {
  if (mode === get().mode) return
  generation++
  set({ mode, frame: null, story: [], horizon: 0, tape: null, error: null })
  if (mode === 'live') connectLive()
  else {
    const ws = socket
    socket = null
    ws?.close()
    void restartCluster()
  }
}

async function actLive(a: Action) {
  const post = async (path: string, body?: unknown) => {
    const r = await fetch(path, { method: 'POST', body: JSON.stringify(body ?? {}) })
    if (!r.ok && r.status !== 429) throw new Error(`The cluster refused the command (${r.status}).`)
  }
  const kv = 'kv/' + encodeURIComponent(a.key ?? '')
  const all = get().frame?.nodes ?? []
  switch (a.do) {
    case 'kill': return post('chaos/kill', { node: a.node })
    case 'restart': return post('chaos/restart', { node: a.node })
    case 'slow': return post('chaos/slow', { node: a.node, slow: a.on })
    case 'isolate': return post('chaos/partition', { group: a.group })
    case 'link': return post('chaos/link', { a: a.node, b: a.peer, cut: a.on })
    case 'heal': return post('chaos/heal')
    case 'restore': return post('chaos/reset')
    case 'blackout': await Promise.all(all.map((n) => post('chaos/kill', { node: n.id }))); return
    // The outcome of these arrives with the next frame.
    case 'get': await fetch(kv); return
    case 'put': await fetch(kv, { method: 'PUT', body: a.value }); return
    case 'delete': await fetch(kv, { method: 'DELETE' }); return
  }
}

// ---- shared ----

export async function act(a: Action) {
  try {
    if (get().mode === 'live') return await actLive(a)
    if (get().tape) setPlaying(true)
    await sim().call('act', a)
    if (!get().playing) await pull(get().frame?.now ?? 0, get().story.length)
  } catch (e) {
    fail(e)
  }
}

export const leaderOf = (f: Frame | null) =>
  f?.nodes.filter((n) => n.role === 'leader').sort((a, b) => b.term - a.term)[0]

// ---- sharing ----

const encode = (o: unknown) => btoa(unescape(encodeURIComponent(JSON.stringify(o)))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
const decode = (s: string) => JSON.parse(decodeURIComponent(escape(atob(s.replace(/-/g, '+').replace(/_/g, '/')))))

export async function shareLink() {
  const r = get().tape ?? (await recording())
  return `${location.origin}${location.pathname}#run=${encode(r)}`
}

export function start() {
  const shared = location.hash.match(/^#run=(.+)$/)
  let rec: Recording | null = null
  if (shared) {
    try { rec = decode(shared[1]) } catch { set({ error: 'That replay link is damaged, so a new cluster was started.' }) }
  } else if (['lab', 'evidence', 'how'].includes(location.hash.slice(1))) {
    set({ page: location.hash.slice(1) as Page })
  }
  if (rec && rec.until <= 600 * SECOND && Array.isArray(rec.actions)) {
    // Open at the start of the interesting part, with the whole tape loaded.
    const tape = rec
    void load(tape, { playing: false, tape, horizon: tape.until })
  } else void restartCluster()
  last = performance.now()
  requestAnimationFrame(loop)
  // The Go gateway serves this same page next to a real cluster.
  fetch('cluster').then((r) => (r.headers.get('content-type')?.includes('json') ? r.json() : null))
    .then((c) => c?.nodes && set({ liveAvailable: true })).catch(() => {})
}

export function go(page: Page) {
  history.replaceState(null, '', page === 'console' ? location.pathname : '#' + page)
  set({ page })
  scrollTo(0, 0)
}
