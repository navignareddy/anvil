import { useState } from 'react'
import etcd from '../../../results/bench-etcd.json'
import anvil from '../../../results/bench-anvil.json'
import check from '../../../results/check.json'
import failover from '../../../results/failover.json'
import machine from '../../../results/machine.json'
import torture from '../../../results/torture.json'

const n = (x: number) => Math.round(x).toLocaleString('en-US')
const ANVIL = '#1f6f9c'
const ETCD = '#c07a2c'

export function Evidence() {
  return (
    <div>
      <h1 className="text-[clamp(3rem,7vw,5.5rem)] !font-black">
        {n(check.runs)} disasters.<br />{check.runs === check.passed ? 'Zero' : n(check.runs - check.passed)} broken promises.
      </h1>
      <p className="mt-4 max-w-[66ch] text-[17px] text-soft">
        Every run crashes servers, cuts links and loses messages for {check.virtualSecondsPerRun} simulated seconds. Porcupine then checks that each answer could have come from one server that never failed. A run it can't decide counts as a failure.
      </p>
      <dl className="mt-8 grid grid-cols-2 gap-x-8 gap-y-5 border-y border-line py-6 md:grid-cols-4">
        {[
          [check.operations, 'confirmed operations checked'], [check.crashes, 'server crashes'],
          [check.crashesDuringFlush, 'of them in the middle of a disk flush'], [check.fullBlackouts, 'blackouts of all five servers'],
          [check.partitions, 'network splits'], [check.elections, 'elections'],
          [check.unflushedBytesDropped, 'unflushed bytes thrown away'], [check.wallSeconds, 'seconds to run it all'],
        ].map(([v, l]) => (
          <div key={l as string} className="flex flex-col-reverse"><dt className="text-sm text-soft">{l}</dt><dd className="font-stamp text-4xl font-extrabold">{n(v as number)}</dd></div>
        ))}
      </dl>

      <div className="mt-12 grid gap-x-14 gap-y-12 lg:grid-cols-2">
        <Bugs />
        <Failover />
      </div>
      <Throughput />

      <section className="mt-12 border-t border-line pt-6">
        <h2 className="text-3xl">Read these numbers with care</h2>
        <ul className="mt-3 max-w-[72ch] list-disc space-y-1 pl-5">
          <li>Measured on {machine.date}: {machine.cpu}, {machine.cores} cores, {machine.os}, {machine.go}.</li>
          <li>All five servers and the load generator shared that one machine and one disk. A real network adds delay to every write.</li>
          <li>It is a virtual machine, so a "flush" may end in the host's cache. Compare the two systems with each other, not with other people's numbers.</li>
          <li>etcd does more per request: it keeps old versions of every key and stores data on disk, not just the log. Anvil keeps its data in memory.</li>
          <li>Real processes were tested too: {torture.kills} kills with SIGKILL and {torture.partitions} splits in {torture.seconds} seconds, {n(torture.operations)} operations, {torture.linearizable ? 'all linearizable' : 'NOT linearizable'}.</li>
        </ul>
        <p className="mt-4">Repeat all of it with <code className="num bg-sheet px-1.5 py-0.5">make evidence</code>.</p>
      </section>
    </div>
  )
}

function Bugs() {
  return (
    <section>
      <h2 className="text-3xl">Planted bugs get caught</h2>
      <p className="mt-2 text-soft">Share of runs that noticed, with one safety rule removed.</p>
      <ul className="mt-5 space-y-4">
        {check.bugs.map((b) => {
          const share = (100 * b.caught) / b.runs
          return (
            <li key={b.name}>
              <div className="flex items-baseline justify-between gap-4"><span>{b.title}</span><b className="num font-semibold">{share.toFixed(0)}%</b></div>
              <div className="mt-1.5 h-3 bg-pit"><div className="h-3" style={{ width: `${share}%`, background: ANVIL }} /></div>
            </li>
          )
        })}
      </ul>
      <p className="mt-4 text-sm text-soft">
        A fifth bug, committing entries from earlier terms, never showed up in 6,000 random runs. It took a hand-written test. <a className="link" href="https://github.com/navignareddy/anvil/blob/main/docs/the-bug-chaos-missed.md">Read why</a>
      </p>
    </section>
  )
}

function Failover() {
  const [hover, setHover] = useState<number | null>(null)
  const size = 25
  const lo = Math.floor(Math.min(...failover.samplesMs) / size)
  const hi = Math.floor(Math.max(...failover.samplesMs) / size)
  const bins = Array.from({ length: hi - lo + 1 }, (_, i) => failover.samplesMs.filter((s) => Math.floor(s / size) === lo + i).length)
  const top = Math.max(...bins)
  const W = 560
  const H = 210
  const bw = W / bins.length
  const every = Math.max(1, Math.ceil(bins.length / 8))
  return (
    <section>
      <h2 className="text-3xl">Writes resume {Math.round(failover.medianMs)} ms after a leader dies</h2>
      <p className="mt-2 text-soft">Median of {failover.rounds} leaders killed with SIGKILL. The slowest took {Math.round(failover.maxMs)} ms.</p>
      <svg viewBox={`-4 -20 ${W + 8} ${H + 62}`} className="mt-4 w-full" role="img"
        aria-label={`Histogram of failover times. Median ${Math.round(failover.medianMs)} ms, 99th percentile ${Math.round(failover.p99Ms)} ms.`}>
        {bins.map((c, i) => {
          const h = (c / top) * H
          const r = Math.min(4, h)
          return (
            <g key={i} onPointerEnter={() => setHover(i)} onPointerLeave={() => setHover(null)}>
              <rect x={i * bw} y="0" width={bw} height={H} fill="transparent" />
              {c > 0 && <path d={`M${i * bw + 1} ${H}V${H - h + r}q0 ${-r} ${r} ${-r}h${bw - 2 - 2 * r}q${r} 0 ${r} ${r}V${H}Z`} fill={ANVIL} opacity={hover === null || hover === i ? 1 : 0.45} />}
              {hover === i && <text x={Math.min(W - 95, Math.max(95, (i + 0.5) * bw))} y={Math.max(-6, H - h - 8)} textAnchor="middle" fontSize="14" fontWeight="600" fill="#12181b">{c} {c === 1 ? 'kill' : 'kills'}, {(lo + i) * size} to {(lo + i + 1) * size} ms</text>}
              {i % every === 0 && <text x={i * bw} y={H + 20} fontSize="13" className="num" fill="#414e55" textAnchor={i === 0 ? 'start' : 'middle'}>{(lo + i) * size}</text>}
            </g>
          )
        })}
        <line x1="0" x2={W} y1={H} y2={H} stroke="#12181b" />
        <text x={W} y={H + 38} textAnchor="end" fontSize="13" fill="#414e55">milliseconds without a confirmed write</text>
      </svg>
    </section>
  )
}

function Throughput() {
  const row = (d: typeof anvil, op: string, c: number) => d.find((r) => r.op === op && r.clients === c)
  const levels = [...new Set(anvil.map((r) => r.clients))]
  return (
    <section className="mt-14">
      <div className="flex flex-wrap items-baseline justify-between gap-x-8 gap-y-2">
        <h2 className="text-3xl">Side by side with etcd {machine.etcd}</h2>
        <ul className="flex gap-5 text-sm">
          <li className="flex items-center gap-2"><i className="size-3" style={{ background: ANVIL }} />Anvil</li>
          <li className="flex items-center gap-2"><i className="size-3" style={{ background: ETCD }} />etcd</li>
        </ul>
      </div>
      <p className="mt-2 max-w-[70ch] text-soft">Same machine, five servers each, {anvil[0].valueBytes}-byte values, disk flushes on, linearizable reads. Each client sends its next request when the last one is confirmed.</p>
      <div className="mt-6 grid gap-x-14 gap-y-8 lg:grid-cols-2">
        {(['write', 'read'] as const).map((op) => {
          const max = Math.max(...[...anvil, ...etcd].filter((r) => r.op === op).map((r) => r.perSecond))
          return (
            <figure key={op}>
              <figcaption className="mb-3 font-semibold">{op === 'write' ? 'Writes' : 'Reads'} per second</figcaption>
              {levels.map((c) => (
                <div key={c} className="mb-3 grid grid-cols-[84px_1fr] items-center gap-3">
                  <span className="text-right text-sm text-soft">{c} {c === 1 ? 'client' : 'clients'}</span>
                  <div className="space-y-[2px]">
                    {([[anvil, ANVIL, 'Anvil'], [etcd, ETCD, 'etcd']] as const).map(([d, color, name]) => {
                      const r = row(d as typeof anvil, op, c)
                      return r && (
                        <div key={name} className="flex items-center gap-2" title={`${name}: ${n(r.perSecond)} per second, median ${r.p50Ms.toFixed(1)} ms, p99 ${r.p99Ms.toFixed(1)} ms`}>
                          <i className="h-4 rounded-r-[4px]" style={{ width: `${(r.perSecond / max) * 82}%`, background: color }} />
                          <span className="num text-xs">{n(r.perSecond)}</span>
                        </div>
                      )
                    })}
                  </div>
                </div>
              ))}
            </figure>
          )
        })}
      </div>
      <div className="mt-6 overflow-x-auto">
        <table className="num w-full min-w-[620px] text-right text-sm">
          <caption className="pb-2 text-left font-sans font-semibold">Latency in milliseconds, median / p99</caption>
          <thead><tr className="border-b border-ink text-soft">
            <th className="py-1.5 text-left font-medium">Clients</th>
            {['Anvil write', 'etcd write', 'Anvil read', 'etcd read'].map((h) => <th key={h} className="py-1.5 font-medium">{h}</th>)}
          </tr></thead>
          <tbody>
            {levels.map((c) => (
              <tr key={c} className="border-b border-line/70">
                <td className="py-1.5 text-left">{c}</td>
                {[row(anvil, 'write', c), row(etcd, 'write', c), row(anvil, 'read', c), row(etcd, 'read', c)].map((r, i) => (
                  <td key={i} className="py-1.5">{r ? `${r.p50Ms.toFixed(1)} / ${r.p99Ms.toFixed(1)}` : '–'}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}
