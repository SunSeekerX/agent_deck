import { memo, useSyncExternalStore } from 'react'
import type { EngineTelemetry } from '../scene/types'

export interface TelemetryStore {
  getSnapshot: () => EngineTelemetry
  subscribe: (listener: () => void) => () => void
  publish: (next: EngineTelemetry) => void
}

const INITIAL_TELEMETRY: EngineTelemetry = {
  fps: 60,
  triangles: 0,
  drawCalls: 0,
  rendererLabel: 'WebGL2 ACES PBR',
  webglSupported: true,
}

export function createTelemetryStore(): TelemetryStore {
  let snapshot: EngineTelemetry = INITIAL_TELEMETRY
  const listeners = new Set<() => void>()

  return {
    getSnapshot: () => snapshot,
    subscribe: (listener: () => void) => {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
    publish: (next: EngineTelemetry) => {
      if (
        snapshot.fps === next.fps &&
        snapshot.triangles === next.triangles &&
        snapshot.drawCalls === next.drawCalls &&
        snapshot.rendererLabel === next.rendererLabel &&
        snapshot.webglSupported === next.webglSupported
      ) {
        return
      }
      snapshot = next
      listeners.forEach((l) => l())
    },
  }
}

interface TelemetryBadgeProps {
  store: TelemetryStore
  variant: 'landing' | 'studio'
}

/**
 * Isolated leaf telemetry indicator subscribed via useSyncExternalStore so periodic
 * FPS / triangle updates NEVER trigger a re-render of HeroStage or ShowroomControls.
 */
export const TelemetryBadge = memo(function TelemetryBadge({ store, variant }: TelemetryBadgeProps) {
  const telemetry = useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot)

  if (variant === 'studio') {
    return (
      <span className="font-mono-tech rounded bg-[var(--bg-pill)] px-1.5 py-0.5 text-[10.5px] font-bold text-[var(--accent-cyan)]">
        {telemetry.fps} FPS
      </span>
    )
  }

  return (
    <div className="glass-panel hidden items-center gap-2.5 rounded-xl px-3 py-1.5 text-[11px] font-semibold text-[var(--text-secondary)] md:flex">
      <span className="inline-flex items-center gap-1.5 text-[var(--accent-emerald)]">
        <span className="h-2 w-2 rounded-full bg-emerald-400" />
        <span className="font-mono-tech">{telemetry.fps} FPS</span>
      </span>
      <span className="opacity-30">|</span>
      <span className="font-mono-tech">{telemetry.rendererLabel}</span>
      {telemetry.triangles > 0 && (
        <>
          <span className="opacity-30">|</span>
          <span className="font-mono-tech">{(telemetry.triangles / 1000).toFixed(1)}K tris</span>
        </>
      )}
    </div>
  )
})
