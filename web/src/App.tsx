import { useCallback, useState } from 'react'
import type { Page } from './engine/store'
import { go, setMode, useStore } from './engine/store'
import { Console } from './pages/Console'
import { Evidence } from './pages/Evidence'
import { How } from './pages/How'
import { Lab } from './pages/Lab'
import type { Scene } from './pages/scenes'
import { play, stopScene } from './pages/scenes'

const TABS: { id: Page; label: string }[] = [
  { id: 'console', label: 'Break it' }, { id: 'lab', label: 'Safety lab' },
  { id: 'evidence', label: 'Evidence' }, { id: 'how', label: 'How it works' },
]

export function App() {
  const { page, mode, liveAvailable } = useStore()
  const [caption, setCaption] = useState<string | null>(null)
  const stop = useCallback(() => { stopScene(); setCaption(null) }, [])
  const show = (s: Scene) => {
    if (mode === 'live') setMode('private')
    go('console')
    void play(s, setCaption)
  }
  return (
    <div className="mx-auto max-w-[1360px] px-4 pb-14 sm:px-8">
      <header className="flex flex-wrap items-center gap-x-8 gap-y-2 py-4">
        <a href="./" className="flex items-center gap-2.5" aria-label="Anvil, home">
          <svg viewBox="0 0 32 24" className="h-7" aria-hidden><path d="M2 5h9v2h19v3c-5 0-8 2-9 5v2h3v5H9v-5h3v-2c0-4-5-5-10-10z" fill="#12181b" /><path d="M13 2h15v3H13z" fill="#e8440a" /></svg>
          <span className="font-stamp text-3xl font-black leading-none">Anvil</span>
        </a>
        <nav className="-mx-2 flex overflow-x-auto" aria-label="Pages">
          {TABS.map((t) => (
            <button key={t.id} aria-current={page === t.id ? 'page' : undefined} onClick={() => { if (t.id !== 'console') stop(); go(t.id) }}
              className={`whitespace-nowrap border-b-[3px] px-3 py-2 font-semibold ${page === t.id ? 'border-hot' : 'border-transparent hover:border-line'}`}>{t.label}</button>
          ))}
        </nav>
        <div className="ml-auto flex items-center gap-4">
          {liveAvailable && page === 'console' && (
            <div className="flex" role="group" aria-label="Cluster">
              {([['private', 'Private simulation'], ['live', 'Live processes']] as const).map(([m, l]) => (
                <button key={m} aria-pressed={mode === m} onClick={() => { stop(); setMode(m) }}
                  className={`min-h-10 px-3 text-sm font-semibold ${mode === m ? 'bg-ink text-white' : 'bg-sheet hover:bg-white'}`}>{l}</button>
              ))}
            </div>
          )}
          <a className="link font-semibold" href="https://github.com/navignareddy/anvil">Source</a>
        </div>
      </header>
      <main className={page === 'console' ? '' : 'pt-6'}>
        {page === 'console' && <Console caption={caption} onStop={stop} />}
        {page === 'lab' && <Lab />}
        {page === 'evidence' && <Evidence />}
        {page === 'how' && <How onPlay={show} />}
      </main>
    </div>
  )
}
