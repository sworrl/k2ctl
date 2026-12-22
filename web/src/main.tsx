import React from 'react'
import ReactDOM from 'react-dom/client'
import App from './App'
import CameraCard from './components/CameraCard'
import '@fontsource-variable/oxanium'
import '@fontsource-variable/plus-jakarta-sans'
import '@fontsource-variable/jetbrains-mono'
import './styles.css'
import { fxTier } from './tier'

document.documentElement.dataset.fx = fxTier()
document.documentElement.dataset.theme = localStorage.getItem('k2ctl.theme') || 'cyan'

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    {location.pathname === '/camera' ? <div className="app"><CameraCard full /></div> : <App />}
  </React.StrictMode>,
)
