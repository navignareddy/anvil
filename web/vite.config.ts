import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// A relative base lets the same build work on GitHub Pages, inside the Go
// binary, and from any sub-path.
export default defineConfig({
  base: './',
  plugins: [react(), tailwindcss()],
  server: {
    proxy: Object.fromEntries(
      ['/cluster', '/chaos', '/kv', '/events'].map((p) => [p, { target: 'http://127.0.0.1:8080', ws: true }]),
    ),
  },
})
