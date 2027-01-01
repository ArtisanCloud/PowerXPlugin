import {
  createStandalonePanelHost,
  PanelError,
  type Bindings,
  type PanelHost,
} from '@artisan-cloud/plugin-framework-client/agent-panel'

export type PanelSource =
  | { mode: 'hosted'; host: PanelHost }
  | { mode: 'standalone'; bindings: Bindings }

/** Call once per mounted surface. The application must supply the signed-in
 * context and replace the identity epoch whenever that binding changes. */
export function useAgentPanelHost(source: PanelSource): PanelHost {
  if (source.mode === 'hosted' && source.host?.mode === 'hosted') return source.host
  if (source.mode === 'standalone' && typeof source.bindings?.resolve === 'function' && typeof source.bindings.readContext === 'function')
    return createStandalonePanelHost(source.bindings)
  throw new PanelError('unavailable')
}
