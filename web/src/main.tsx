import '@fontsource-variable/big-shoulders'
import '@fontsource-variable/instrument-sans'
import '@fontsource-variable/spline-sans-mono'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { App } from './App'
import { start } from './engine/store'
import './styles.css'

start()
createRoot(document.getElementById('root')!).render(<StrictMode><App /></StrictMode>)
