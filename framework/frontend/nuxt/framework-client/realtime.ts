import { classifyPowerXApiAuthError } from './api-errors';
import { getPowerXHostSession } from './host-session';
import { isPowerXEmbedded } from './bridge';
import {
  createPluginSSEClient,
  type PluginSSEClient,
  type PluginSSEConnectOptions,
  type PluginSSEOptions,
  type PluginSSEStreamOptions,
} from "./sse";
import {
  createPluginWsBusClient,
  createPluginWsClient,
  type PluginWsBusClient,
  type PluginWsBusClientOptions,
  type PluginWsOptions,
} from "./ws";

import { createSubscriptions, type RealtimeSubscriptionOptions, type RealtimeSubscriptionRequest, type RealtimeSubscription } from "./ws-subscriptions";

export interface RealtimeContext {
  sessionId?: string;
  token?: string;
  tenantUuid?: string;
  memberUuid?: string;
}

export interface RealtimeClientOptions extends PluginSSEOptions, RealtimeContext, RealtimeSubscriptionOptions {}

export interface RealtimeClient {
  subscribe(request: RealtimeSubscriptionRequest): RealtimeSubscription;
  setContext(context: RealtimeContext): void;
  getContext(): Readonly<RealtimeContext>;
  connectSSE(options: PluginSSEConnectOptions): EventSource;
  connectWS(options?: Omit<PluginWsOptions, "pluginId" | "apiBaseURL" | "token" | "tenantUuid">): WebSocket;
  streamSSE(options: PluginSSEStreamOptions): Promise<void>;
  createWSBus(options?: Omit<PluginWsBusClientOptions, "pluginId" | "apiBaseURL" | "token" | "tenantUuid" | "memberUuid">): PluginWsBusClient;
  close(): void;
}

const normalize = (value?: string) => String(value || "").trim();

// createRealtimeClient is the only entrypoint business code should use for
// browser realtime transports. Context replacement deliberately closes all
// prior connections so a tenant/member switch cannot retain old subscriptions.
export function createRealtimeClient(options: RealtimeClientOptions): RealtimeClient {
  let context: RealtimeContext = {
    sessionId: normalize(options.sessionId),
    token: normalize(options.token),
    tenantUuid: normalize(options.tenantUuid),
    memberUuid: normalize(options.memberUuid),
  };
  const hostSession = isPowerXEmbedded(options.insidePowerX) ? getPowerXHostSession(options.pluginId) : null;
  let currentSnapshot = hostSession?.getReadySnapshot();
  const streams = new Set<AbortController>();
  const sources = new Set<EventSource>();
  const sockets = new Set<WebSocket>();
  const wsClients = new Set<PluginWsBusClient>();

  const sseClient = (): PluginSSEClient => createPluginSSEClient({
    ...options,
    token: context.token,
    tenantUuid: context.tenantUuid,
  });
  let managed: ReturnType<typeof createSubscriptions> | undefined;
  const closeConnections = (refresh = false) => {
    if (refresh) managed?.pause();
    else {
      managed?.close();
      managed = undefined;
    }
    streams.forEach(controller => controller.abort()); streams.clear();
    sources.forEach((source) => source.close());
    sources.clear();
    sockets.forEach((socket) => socket.close());
    sockets.clear();
    wsClients.forEach((client) => client.disconnect());
    wsClients.clear();
  };
  const setContext = (next: RealtimeContext) => {
    const normalized: RealtimeContext = {
      sessionId: normalize(next.sessionId),
      token: normalize(next.token),
      tenantUuid: normalize(next.tenantUuid),
      memberUuid: normalize(next.memberUuid),
    };
    if (normalized.sessionId === context.sessionId && normalized.token === context.token && normalized.tenantUuid === context.tenantUuid && normalized.memberUuid === context.memberUuid) return;
    closeConnections();
    context = normalized;
  };

  const unsubscribe = hostSession?.subscribe(state => {
    const next = hostSession.getReadySnapshot();
    const same = currentSnapshot && hostSession.isSameSession(currentSnapshot);
    // Pause while the new token is unverified. The host advances the epoch
    // if validation changes the tenant or member, even within a login.
    if (state.status === "applying" && same) return closeConnections(true);
    if (next === currentSnapshot) return;
    if (same && next) managed?.resume(next.accessToken);
    else closeConnections();
    currentSnapshot = next;
  });
  let closed = false;
  const close = () => { closed = true; unsubscribe?.(); closeConnections(); };
  return {
    subscribe(request) {
      if (closed) throw new Error("WS_CLIENT_CLOSED");
      const snapshot = hostSession?.getReadySnapshot();
      const tenantUuid = hostSession ? snapshot?.identity?.tenantUuid : context.tenantUuid;
      const memberUuid = hostSession ? snapshot?.identity?.memberUuid : context.memberUuid;
      if (!tenantUuid || !memberUuid || !options.pluginId) throw new Error("WS_IDENTITY_REQUIRED");
      managed ??= createSubscriptions({
        ...options, insidePowerX: !!hostSession, tenantUuid, memberUuid,
        token: snapshot?.accessToken ?? context.token,
        onSessionError(error) {
          const snapshot = hostSession?.getReadySnapshot();
          if (!options.apiClient && snapshot && hostSession?.isCurrent(snapshot)) {
            const failure = classifyPowerXApiAuthError({ status: 401, _data: (error as any)?.data });
            try {
              if (failure.code === "IAM_CONTEXT_USER_SESSION_INVALID") {
                hostSession.reportSessionInvalid(snapshot, failure.code);
              } else if (failure.kind === "user-session-expired" || failure.kind === "user-session-invalid") {
                hostSession.invalidate("PLUGIN_AUTH_REQUIRED", "identity");
              }
            } catch (cause) { options.onSessionError?.(cause); return; }
          }
          options.onSessionError?.(error);
        },
      });
      return managed.subscribe(request);
    },
    setContext,
    getContext: () => ({ ...context }),
    connectSSE: (connectOptions) => {
      const source = sseClient().connect({ ...connectOptions, token: connectOptions.token || context.token, tenantUuid: connectOptions.tenantUuid || context.tenantUuid });
      sources.add(source);
      return source;
    },
    connectWS: (wsOptions = {}) => {
      const socket = createPluginWsClient({
        wsBaseURL: options.wsBaseURL,
        wsPath: options.wsPath,
        ...wsOptions,
        pluginId: options.pluginId,
        apiBaseURL: options.apiBaseURL,
        hostBaseURL: options.hostBaseURL,
        insidePowerX: options.insidePowerX,
        token: context.token,
        tenantUuid: context.tenantUuid,
      }).connect();
      sockets.add(socket);
      return socket;
    },
    streamSSE: async streamOptions => {
      const controller = new AbortController(); streams.add(controller);
      const abort = () => controller.abort();
      if (streamOptions.signal?.aborted) abort();
      streamOptions.signal?.addEventListener('abort', abort, { once: true });
      try { await sseClient().stream({ ...streamOptions, signal: controller.signal, token: streamOptions.token || context.token, tenantUuid: streamOptions.tenantUuid || context.tenantUuid }); }
      finally { streams.delete(controller); streamOptions.signal?.removeEventListener('abort', abort); }
    },
    createWSBus: (wsOptions = {}) => {
      const client = createPluginWsBusClient({ wsBaseURL: options.wsBaseURL, wsPath: options.wsPath, ...wsOptions, pluginId: options.pluginId, apiBaseURL: options.apiBaseURL, hostBaseURL: options.hostBaseURL, insidePowerX: options.insidePowerX, token: context.token, tenantUuid: context.tenantUuid, memberUuid: context.memberUuid });
      wsClients.add(client);
      return client;
    },
    close,
  };
}
