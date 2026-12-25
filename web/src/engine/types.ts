// Mirrors internal/view and internal/session.
export type Role = 'leader' | 'follower' | 'candidate' | 'pre-candidate' | 'down'

export interface Slot { i: number; t: number; l: string }

export interface NodeView {
  id: number; up: boolean; slow: boolean; role: Role; term: number; leader: number
  votes: number; commit: number; last: number; snap: number; keys: number
  log: Slot[]; cut: number[]
}

export interface Flight {
  id: number; from: number; to: number; kind: string; entries: number
  reject: boolean; lost: boolean; sent: number; arrives: number
}

export interface StoryEvent {
  at: number; kind: string; node?: number; peer?: number; term?: number
  index?: number; lost?: number; group?: number[]
}

export interface UserOp {
  n: number; op: 'get' | 'put' | 'delete' | 'cas'; key: string; value: string
  state: 'waiting' | 'ok' | 'unknown'; found: boolean; answer: string
  at: number; took: number; attempt: number
}

export interface Frame {
  now: number; nodes: NodeView[]; flights: Flight[]; story: StoryEvent[]; storyFrom: number
  user: UserOp[]; confirmed: number; unknown: number; violations: string[] | null
  traffic?: { from: number; to: number; rate: number }[]
}

export type Rule = 'skip-flush' | 'stale-reads' | 'skip-dedup' | 'skip-vote-check'

export interface Setup { seed: number; lab?: boolean; break?: Rule }

export interface Action {
  do: 'kill' | 'restart' | 'slow' | 'isolate' | 'link' | 'heal' | 'blackout' | 'restore' | 'put' | 'get' | 'delete'
  at?: number; node?: number; peer?: number; group?: readonly number[]; on?: boolean; key?: string; value?: string
}

export interface Recording { setup: Setup; actions: Action[]; until: number }

export interface Line {
  client: number; call: number; return: number; text: string; op: string; value: string; bad: boolean
}

export interface Verdict {
  linearizable: boolean; timedOut: boolean; confirmed: number; unknown: number
  key?: string; lines?: Line[]; allowed?: string[]; broken?: string[]
}

export interface LabResult {
  seed: number; passed: boolean; crashes: number; partitions: number; elections: number; verdict: Verdict
}

export const SECOND = 1_000_000
export const MAJORITY = 3
