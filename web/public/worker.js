// Runs the Go cluster, compiled to WebAssembly, off the main thread.
importScripts('wasm_exec.js')

const ready = new Promise((resolve, reject) => {
  self.anvilReady = resolve
  const go = new Go()
  fetch('anvil.wasm')
    .then((r) => {
      if (!r.ok) throw new Error('anvil.wasm: ' + r.status)
      return r.arrayBuffer()
    })
    .then((b) => WebAssembly.instantiate(b, go.importObject))
    .then(({ instance }) => go.run(instance))
    .catch(reject)
})

self.onmessage = async ({ data: { id, fn, arg } }) => {
  try {
    await ready
    self.postMessage({ id, ...JSON.parse(self.anvil[fn](JSON.stringify(arg ?? {}))) })
  } catch (e) {
    self.postMessage({ id, error: String(e.message ?? e) })
  }
}
