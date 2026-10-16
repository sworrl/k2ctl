import React from 'react'
import ReactDOM from 'react-dom/client'
import App from './App'
import CameraCard from './components/CameraCard'
import '@fontsource-variable/space-grotesk'
import './styles.css'
import { fxTier } from './tier'

document.documentElement.dataset.fx = fxTier()

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    {location.pathname === '/camera' ? <div className="app"><CameraCard full /></div> : <App />}
  </React.StrictMode>,
)
