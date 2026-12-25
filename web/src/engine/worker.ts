// A promise-based wrapper around public/worker.js.
export class Engine {
  private worker = this.spawn()
  private next = 0
  private waiting = new Map<number, { resolve: (v: never) => void; reject: (e: Error) => void }>()

  private spawn() {
    const worker = new Worker(new URL('worker.js', document.baseURI))
    worker.onmessage = ({ data }) => {
      const w = this.waiting.get(data.id)
      this.waiting.delete(data.id)
      if (data.error) w?.reject(new Error(data.error))
      else w?.resolve(data.ok as never)
    }
    worker.onerror = (e) => {
      for (const w of this.waiting.values()) w.reject(new Error(e.message || 'The simulator could not start.'))
      this.waiting.clear()
    }
    return worker
  }

  call<T>(fn: string, arg?: unknown): Promise<T> {
    const id = this.next++
    return new Promise<T>((resolve, reject) => {
      this.waiting.set(id, { resolve, reject })
      this.worker.postMessage({ id, fn, arg })
    })
  }

  /** Like call, but gives up after `ms` and replaces the stuck worker. */
  async callWithin<T>(ms: number, fn: string, arg?: unknown): Promise<T | null> {
    let timer = 0
    const late = new Promise<null>((r) => { timer = window.setTimeout(() => r(null), ms) })
    const result = await Promise.race([this.call<T>(fn, arg), late])
    clearTimeout(timer)
    if (result === null) {
      this.worker.terminate()
      this.waiting.clear()
      this.worker = this.spawn()
    }
    return result
  }

  stop() {
    this.worker.terminate()
  }
}
