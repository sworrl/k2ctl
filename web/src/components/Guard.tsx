import { Component, type ReactNode } from 'react'

// Error boundary for one card. A card that throws while rendering shows a small error card
// in its place; the rest of the dashboard and the live socket keep running.
export default class Guard extends Component<{ name: string; className?: string; children: ReactNode }, { err: string }> {
  state = { err: '' }
  static getDerivedStateFromError(e: unknown) { return { err: e instanceof Error ? e.message : String(e) } }
  componentDidCatch(e: unknown) { console.error(`k2ctl: ${this.props.name} card failed`, e) }
  render() {
    if (!this.state.err) return this.props.children
    return <div className={`card ${this.props.className ?? ''}`}><h2>{this.props.name}</h2><div className="errors"><div>This card failed: {this.state.err}</div></div></div>
  }
}
