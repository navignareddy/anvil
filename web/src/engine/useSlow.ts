import { useEffect, useState } from 'react'
import { useStore } from './store'
import type { Frame } from './types'

/** The current frame, at most every `ms`. Panels of text need not redraw at 60 Hz. */
export function useSlowFrame(ms = 120): Frame | null {
  const [f, setF] = useState(useStore.getState().frame)
  useEffect(() => {
    let last = 0
    let timer = 0
    const take = () => { last = performance.now(); timer = 0; setF(useStore.getState().frame) }
    const off = useStore.subscribe((s, p) => {
      if (s.frame === p.frame || timer) return
      const wait = ms - (performance.now() - last)
      if (wait <= 0) take()
      else timer = window.setTimeout(take, wait)
    })
    take()
    return () => { off(); clearTimeout(timer) }
  }, [ms])
  return f
}
