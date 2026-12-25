import type { Scene } from './scenes'
import { SCENES } from './scenes'

export function How({ onPlay }: { onPlay: (s: Scene) => void }) {
  return (
    <div>
      <h1 className="max-w-[16ch] text-6xl !font-black">Four promises, and how to see them kept</h1>
      <p className="mt-3 max-w-[62ch] text-[17px] text-soft">
        Anvil stores every value on five servers and uses the Raft algorithm to agree on the order of changes. Each promise below plays out on a fresh cluster in about half a minute.
      </p>
      <ul className="mt-8">
        {SCENES.map((s) => (
          <li key={s.id} className="grid items-center gap-x-10 gap-y-3 border-t border-line py-6 md:grid-cols-[minmax(0,5fr)_minmax(0,6fr)_auto]">
            <h2 className="text-3xl">{s.promise}</h2>
            <p className="max-w-[58ch]">{s.why}</p>
            <button className="btn btn-ink justify-self-start" onClick={() => onPlay(s)}>Show me</button>
          </li>
        ))}
      </ul>

      <section className="mt-8 border-t border-line pt-8">
        <h2 className="text-4xl">One codebase, two worlds</h2>
        <p className="mt-3 max-w-[62ch] text-[17px] text-soft">
          The consensus code never reads a clock, opens a socket or starts a goroutine. Time and messages are handed to it. So the exact code that runs on real servers also runs in a simulator, where every disaster can be replayed from its seed.
        </p>
        <Diagram />
      </section>

      <section className="mt-10 border-t border-line pt-8">
        <h2 className="text-4xl">What it does not do</h2>
        <ul className="mt-3 max-w-[62ch] list-disc space-y-1 pl-5">
          <li>Servers can't be added or removed while it runs.</li>
          <li>All data lives in memory, with the log and snapshots on disk, so it must fit in memory.</li>
          <li>Any server can be trusted. Raft handles crashes, not servers that lie.</li>
          <li>There is no login or encryption. Run it on a network you trust.</li>
        </ul>
      </section>
    </div>
  )
}

function Diagram() {
  const box = (x: number, y: number, w: number, title: string, sub: string, dark = false) => (
    <g transform={`translate(${x} ${y})`}>
      <path d={`M10 0H${w}V54L${w - 10} 64H0V10Z`} fill={dark ? '#12181b' : '#eef2f3'} />
      <text x="16" y="28" className="font-stamp" fontWeight="800" fontSize="21" fill={dark ? '#fff' : '#12181b'}>{title}</text>
      <text x="16" y="48" fontSize="13.5" fill={dark ? '#cfd5d8' : '#414e55'}>{sub}</text>
    </g>
  )
  return (
    <div className="mt-6 overflow-x-auto">
      <svg viewBox="0 0 980 330" className="w-full min-w-[760px]" role="img" aria-label="The simulator and the real server both drive the same replica, which contains the Raft core, the write-ahead log and the key-value store.">
        <g stroke="#12181b" strokeWidth="2" fill="none">
          <path d="M250 92H340M250 238H340M640 92H730M640 238H730" />
          <path d="M332 86l8 6-8 6M332 232l8 6-8 6M722 86l8 6-8 6M722 232l8 6-8 6" />
        </g>
        <path d="M356 20H640V294L624 310H340V36Z" fill="#dfe5e7" stroke="#12181b" strokeWidth="2" />
        <text x="364" y="52" className="font-stamp" fontWeight="800" fontSize="21">The same Go code</text>
        {box(364, 66, 252, 'Raft core', 'elections, log, safe reads', true)}
        {box(364, 142, 252, 'Write-ahead log', 'checksums, flushes, snapshots', true)}
        {box(364, 218, 252, 'Key-value store', 'request IDs applied once', true)}
        {box(0, 60, 250, 'Simulator', 'fake clock, network and disks')}
        {box(0, 206, 250, 'Real server', 'gRPC, files, real time')}
        {box(730, 60, 250, 'Porcupine', 'judges every client answer')}
        {box(730, 206, 250, 'HTTP API and metrics', 'clients, Prometheus, Grafana')}
        <text x="0" y="150" fontSize="13.5" fill="#414e55">your browser, the tests, CI</text>
        <text x="0" y="296" fontSize="13.5" fill="#414e55">five processes or containers</text>
      </svg>
    </div>
  )
}
