import React from 'react'
import ReactDOM from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import App from './App'
import { DEMO } from './lib/demo'
import './index.css'

function render() {
  ReactDOM.createRoot(document.getElementById('root')!).render(
    <React.StrictMode>
      <BrowserRouter>
        <App />
      </BrowserRouter>
    </React.StrictMode>,
  )
}

// The demo build answers /api from sample data before the first request goes out.
if (DEMO) void import('./demo').then((m) => m.installDemo()).then(render)
else render()
