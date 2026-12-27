import { getPowerXHostSession, PowerXHostSessionError } from './host-session';
import { isPowerXEmbedded } from './bridge';
import { isPowerXSessionInvalidFrame } from './api-errors';
export interface PluginWsOptions {
  pluginId: string;
  apiBaseURL?: string;
  wsBaseURL?: string;
  hostBaseURL?: string;
  wsPath?: string;
  insidePowerX?: boolean;
  token?: string;
  tenantUuid?: string;
  memberUuid?: string;
  onSessionError?: (error: unknown) => void;
}

export interface PluginWsClient {
  buildURL(): string;
  connect(): WebSocket;
}

export type PluginWsBusStatus =
  | "idle"
  | "connecting"
  | "connected"
  | "reconnecting"
  | "error";

export interface PluginWsBusMessage {
  type?: string;
  message?: string;
  topic?: string;
  payload?: any;
  trace_id?: string;
  request_id?: string;
}

export interface PluginWsBusState {
  status: PluginWsBusStatus;
  connected: boolean;
  tenantUuid: string;
  memberUuid: string;
  welcomeReceived: boolean;
  subscribeSentAt: number;
  ackReceivedAt: number;
  eventReceivedAt: number;
  lastAckRequestID: string;
  lastEventTopic: string;
  lastEventTraceID: string;
  reconnectAttempts: number;
  maxReconnectAttempts: number;
  lastCloseCode: number;
  lastCloseReason: string;
  lastUrl: string;
  lastUrlSource: string;
}

export interface PluginWsBusClientOptions extends PluginWsOptions {
  buildURL?: () => string | { url: string; source?: string };
  reconnectIntervalMs?: number;
  maxReconnectAttempts?: number;
  debug?: boolean;
  logger?: {
    info?: (message: string, data?: Record<string, any>) => void;
    warn?: (message: string, data?: Record<string, any>) => void;
    error?: (message: string, data?: Record<string, any>) => void;
  };
  onStatus?: (state: PluginWsBusState) => void;
  onMark?: (stage: string, extra?: Record<string, any>) => void;
  onEvent?: (message: PluginWsBusMessage) => void;
}

export interface PluginWsBusClient {
  connect(): void;
  disconnect(): void;
  setContext(input: { tenantUuid?: string; memberUuid?: string; token?: string }): void;
  subscribe(topics: Array<string | null | undefined>): void;
  unsubscribe(topics: Array<string | null | undefined>): void;
  getState(): PluginWsBusState;
}

// Grant and upgrade must address the same protected plugin API. A host
// wsPath (often /api/ws) describes the Core bus and cannot select this route.
export function resolvePluginApiBase(options: PluginWsOptions, embedded: boolean): URL {
  const pluginPath = `/_p/${options.pluginId}/api/v1`;
  const configured = options.apiBaseURL?.trim() || (embedded ? pluginPath : "/api/v1");
  const origin = embedded && options.hostBaseURL?.trim()
    ? new URL(options.hostBaseURL, window.location.origin).origin
    : window.location.origin;
  const api = new URL(configured, origin);
  api.pathname = api.pathname.replace(/\/+$/, "");
  if (!["http:", "https:"].includes(api.protocol) || api.username || api.password ||
      api.search || api.hash || (embedded && (!/^[a-zA-Z0-9_-]+(?:[.][a-zA-Z0-9_-]+)*$/.test(options.pluginId) ||
      api.pathname !== pluginPath))) {
    throw new Error("REALTIME_PLUGIN_ENDPOINT_REQUIRED");
  }
  return api;
}

function resolveWsEndpoint(options: PluginWsOptions, embedded: boolean): URL {
  const api = resolvePluginApiBase(options, embedded);
  const url = options.wsBaseURL?.trim() ? new URL(options.wsBaseURL, api.origin) : new URL(api.origin);
  if (!["http:", "https:", "ws:", "wss:"].includes(url.protocol) || url.username || url.password) {
    throw new Error("REALTIME_WS_ORIGIN_INVALID");
  }
  url.protocol = ["https:", "wss:"].includes(url.protocol) ? "wss:" : "ws:";
  url.search = "";
  url.hash = "";
  if (embedded) {
    url.pathname = api.pathname + "/ws";
  } else {
    const local = api.pathname.match(/^(.*\/api)(?:\/v1)?$/);
    const path = options.wsPath?.trim() || (local ? local[1] + "/ws" : "/api/ws");
    url.pathname = path.startsWith("/") ? path : "/" + path;
  }
  return url;
}

export function createPluginWsClient(options: PluginWsOptions): PluginWsClient {
  const buildURL = () => {
    if (typeof window === "undefined") return "";
    const embedded = isPowerXEmbedded(options.insidePowerX);
    const session = embedded ? getPowerXHostSession(options.pluginId) : null;
    const url = resolveWsEndpoint(options, embedded);
    const snapshot = session?.getReadySnapshot();
    if (session && !snapshot) throw new PowerXHostSessionError('PLUGIN_AUTH_REQUIRED');
    const token = String(snapshot?.accessToken || options.token || "").trim();
    const tenant = String(session ? snapshot?.identity?.tenantUuid || '' : options.tenantUuid || "").trim();
    if (token) {
      const authValue = /^Bearer\s/i.test(token) ? token : `Bearer ${token}`;
      url.searchParams.set("authorization", authValue);
    }
    if (tenant) {
      url.searchParams.set("tenant_uuid", tenant);
    }
    return url.toString();
  };

  return {
    buildURL,
    connect: () => {
      const session = isPowerXEmbedded(options.insidePowerX) ? getPowerXHostSession(options.pluginId) : null;
      const snapshot = session?.getReadySnapshot();
      const socket = new WebSocket(buildURL());
      if (session && snapshot) {
        const invalid = (event: MessageEvent) => {
          if (!session.isCurrent(snapshot)) return;
          let payload: any;
          try { payload = JSON.parse(String(event.data)); } catch { return; }
          if (payload?.type !== 'error' || !isPowerXSessionInvalidFrame(payload)) return;
          event.stopImmediatePropagation?.();
          try { session.reportSessionInvalid(snapshot, 'IAM_CONTEXT_USER_SESSION_INVALID'); }
          catch (error) { options.onSessionError?.(error); }
        };
        socket.addEventListener('message', invalid);
        let unsubscribe = () => {};
        let closed = false;
        socket.addEventListener('close', () => { closed = true; unsubscribe(); socket.removeEventListener('message', invalid); }, { once: true });
        unsubscribe = session.subscribe(() => { if (!session.isCurrent(snapshot)) socket.close(1000, 'AUTH_SESSION_CHANGED'); });
        if (closed) unsubscribe();
      }
      return socket;
    },
  };
}

const cloneState = (state: PluginWsBusState): PluginWsBusState => ({
  ...state,
});

const cleanTopics = (topics: Array<string | null | undefined>) =>
  Array.from(
    new Set(
      (Array.isArray(topics) ? topics : [])
        .map((item) => String(item || "").trim())
        .filter(Boolean),
    ),
  );

export function createPluginWsBusClient(
  options: PluginWsBusClientOptions,
): PluginWsBusClient {
  const hostSession = isPowerXEmbedded(options.insidePowerX) ? getPowerXHostSession(options.pluginId) : null;
  let stopHostSession: (() => void) | null = null;
  let ws: WebSocket | null = null;
  let retryTimer: ReturnType<typeof setTimeout> | null = null;
  let manualClosing = false;
  let token = String(options.token || "").trim();
  let tenantUuid = String(options.tenantUuid || "").trim();
  let memberUuid = String(options.memberUuid || "").trim();
  const queuedTopics = new Set<string>();
  const sentTopics = new Set<string>();
  const reconnectIntervalMs = Math.max(
    250,
    Number(options.reconnectIntervalMs || 1500),
  );
  const state: PluginWsBusState = {
    status: "idle",
    connected: false,
    tenantUuid,
    memberUuid,
    welcomeReceived: false,
    subscribeSentAt: 0,
    ackReceivedAt: 0,
    eventReceivedAt: 0,
    lastAckRequestID: "",
    lastEventTopic: "",
    lastEventTraceID: "",
    reconnectAttempts: 0,
    maxReconnectAttempts: Math.max(
      0,
      Number(options.maxReconnectAttempts || 0),
    ),
    lastCloseCode: 0,
    lastCloseReason: "",
    lastUrl: "",
    lastUrlSource: "",
  };

  const emitStatus = () => options.onStatus?.(cloneState(state));
  const emitMark = (stage: string, extra?: Record<string, any>) =>
    options.onMark?.(stage, extra);
  const logInfo = (message: string, data?: Record<string, any>) => {
    if (options.debug) options.logger?.info?.(message, data);
  };

  const buildURL = () => {
    if (typeof window === "undefined") return { url: "", source: "" };
    if (options.buildURL) {
      const resolved = options.buildURL();
      const url = typeof resolved === "string" ? resolved : String(resolved?.url || "");
      const source = typeof resolved === "string" ? "" : String(resolved?.source || "");
      if (!hostSession) return { url, source };
      // Legacy builders may select an origin, never a different plugin or user.
      const custom = new URL(url);
      if (custom.pathname !== resolveWsEndpoint(options, true).pathname) {
        throw new Error("REALTIME_PLUGIN_ENDPOINT_REQUIRED");
      }
      return { url: createPluginWsClient({ ...options, wsBaseURL: custom.origin }).buildURL(), source };
    }
    const client = createPluginWsClient({
      ...options,
      token,
      tenantUuid,
    });
    return { url: client.buildURL(), source: "framework" };
  };

  const flushQueuedTopics = () => {
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    const topics = Array.from(queuedTopics).filter(
      (topic) => topic && !sentTopics.has(topic),
    );
    if (topics.length === 0) return;
    topics.forEach((topic) => sentTopics.add(topic));
    ws.send(JSON.stringify({ type: "subscribe", topics }));
    state.subscribeSentAt = Date.now();
    emitMark("subscribe_sent", { topics });
    emitStatus();
  };

  const disconnect = () => {
    stopHostSession?.(); stopHostSession = null;
    manualClosing = true;
    if (retryTimer) {
      clearTimeout(retryTimer);
      retryTimer = null;
    }
    if (ws) {
      ws.onopen = null;
      ws.onclose = null;
      ws.onerror = null;
      ws.onmessage = null;
      ws.close();
      ws = null;
    }
    state.connected = false;
    state.status = "idle";
    sentTopics.clear();
    emitStatus();
  };

  const connect = () => {
    const hostSnapshot = hostSession?.getReadySnapshot();
    if (hostSession) {
      if (!hostSnapshot) { state.status = 'error'; emitStatus(); return; }
      token = hostSnapshot.accessToken; tenantUuid = hostSnapshot.identity!.tenantUuid || ''; memberUuid = hostSnapshot.identity!.memberUuid || '';
    }
    if (!tenantUuid) return;
    if (
      ws &&
      (ws.readyState === WebSocket.OPEN ||
        ws.readyState === WebSocket.CONNECTING)
    ) {
      flushQueuedTopics();
      return;
    }
    disconnect();
    manualClosing = false;
    if (hostSession && hostSnapshot) stopHostSession = hostSession.subscribe(() => {
      if (!hostSession.isCurrent(hostSnapshot)) {
        if (!hostSession.isSameSession(hostSnapshot)) queuedTopics.clear();
        disconnect();
      }
    });
    state.status = "connecting";
    state.tenantUuid = tenantUuid;
    state.welcomeReceived = false;
    state.subscribeSentAt = 0;
    state.ackReceivedAt = 0;
    state.eventReceivedAt = 0;
    state.lastAckRequestID = "";
    state.lastEventTopic = "";
    state.lastEventTraceID = "";
    state.lastCloseCode = 0;
    state.lastCloseReason = "";
    let resolved;
    try { resolved = buildURL(); }
    catch (error) {
      disconnect();
      state.status = "error";
      emitStatus();
      throw error;
    }
    const diagnostic = new URL(resolved.url);
    diagnostic.searchParams.delete('authorization');
    state.lastUrl = diagnostic.toString();
    state.lastUrlSource = resolved.source;
    emitStatus();
    logInfo("connect", { source: state.lastUrlSource });
    try {
      ws = new WebSocket(resolved.url);
    } catch {
      ws = null;
      state.status = "error";
      emitStatus();
      retryTimer = setTimeout(connect, reconnectIntervalMs);
      return;
    }

    ws.onopen = () => {
      if (hostSnapshot && !hostSession!.isCurrent(hostSnapshot)) return;
      state.connected = true;
      state.status = "connected";
      state.reconnectAttempts = 0;
      emitMark("onopen");
      emitStatus();
      flushQueuedTopics();
    };
    ws.onclose = (event) => {
      state.connected = false;
      state.lastCloseCode = Number(event?.code || 0);
      state.lastCloseReason = String(event?.reason || "").trim();
      state.status = "reconnecting";
      sentTopics.clear();
      emitStatus();
      if (manualClosing) return;
      if (state.lastCloseCode === 1000) {
        state.status = "idle";
        emitMark("closed_normal", {
          code: state.lastCloseCode,
          reason: state.lastCloseReason,
        });
        emitStatus();
        return;
      }
      if (
        state.maxReconnectAttempts > 0 &&
        state.reconnectAttempts >= state.maxReconnectAttempts
      ) {
        state.status = "error";
        emitMark("reconnect_exhausted", {
          attempts: state.reconnectAttempts,
          code: state.lastCloseCode,
          reason: state.lastCloseReason,
        });
        emitStatus();
        return;
      }
      state.reconnectAttempts += 1;
      emitMark("reconnect_scheduled", {
        attempt: state.reconnectAttempts,
        code: state.lastCloseCode,
        reason: state.lastCloseReason,
      });
      retryTimer = setTimeout(connect, reconnectIntervalMs);
    };
    ws.onerror = () => {
      state.connected = false;
      state.status = "error";
      emitStatus();
    };
    ws.onmessage = (event) => {
      if (hostSnapshot && !hostSession!.isCurrent(hostSnapshot)) return;
      if (!event?.data) return;
      let msg: PluginWsBusMessage;
      try { msg = JSON.parse(String(event.data)) as PluginWsBusMessage; } catch { return; }
      {
        const msgType = String(msg?.type || "").toLowerCase();
        if (msgType === 'error' && hostSession && hostSnapshot && isPowerXSessionInvalidFrame(msg)) {
          try { hostSession.reportSessionInvalid(hostSnapshot, 'IAM_CONTEXT_USER_SESSION_INVALID'); }
          catch (error) { state.status = 'error'; emitStatus(); options.onSessionError?.(error); }
          return;
        }
        logInfo("inbound", {
          type: msgType || "unknown",
          topic: String(msg?.topic || "").trim(),
          trace_id: String(
            msg?.trace_id || msg?.payload?.trace_id || "",
          ).trim(),
          req_id: String(
            msg?.payload?.req_id ||
              msg?.payload?.request_id ||
              msg?.request_id ||
              "",
          ).trim(),
        });
        if (msgType === "welcome") {
          state.welcomeReceived = true;
          emitMark("welcome");
          emitStatus();
        } else if (msgType === "ack") {
          state.ackReceivedAt = Date.now();
          state.lastAckRequestID = String(
            msg?.payload?.req_id ||
              msg?.payload?.request_id ||
              msg?.request_id ||
              "",
          ).trim();
          emitMark("ack_received", { topics: msg?.payload?.topics });
          emitStatus();
        } else if (msgType === "event") {
          state.eventReceivedAt = Date.now();
          state.lastEventTopic = String(msg?.topic || "").trim();
          state.lastEventTraceID = String(
            msg?.trace_id || msg?.payload?.trace_id || "",
          ).trim();
          emitMark("event_received", { topic: msg?.topic || "" });
          emitStatus();
        }
        options.onEvent?.(msg);
      }
    };
  };

  return {
    connect,
    disconnect,
    setContext(input) {
      const nextToken = String(input.token || "").trim();
      const nextTenantUuid = String(input.tenantUuid || "").trim();
      const nextMemberUuid = String(input.memberUuid || "").trim();
      const changed = nextToken !== token || nextTenantUuid !== tenantUuid || nextMemberUuid !== memberUuid;
      token = nextToken;
      tenantUuid = nextTenantUuid;
      memberUuid = nextMemberUuid;
      state.tenantUuid = tenantUuid;
      state.memberUuid = memberUuid;
      if (changed) {
        queuedTopics.clear();
        disconnect();
      }
    },
    subscribe(topics) {
      for (const topic of cleanTopics(topics)) queuedTopics.add(topic);
      if ((!ws || ws.readyState === WebSocket.CLOSED) && tenantUuid) {
        state.reconnectAttempts = 0;
        connect();
        return;
      }
      flushQueuedTopics();
    },
    unsubscribe(topics) {
      const cleaned = cleanTopics(topics);
      cleaned.forEach((topic) => {
        queuedTopics.delete(topic);
        sentTopics.delete(topic);
      });
      if (ws && ws.readyState === WebSocket.OPEN && cleaned.length > 0) {
        ws.send(JSON.stringify({ type: "unsubscribe", topics: cleaned }));
        emitMark("unsubscribe_sent", { topics: cleaned });
      }
    },
    getState() {
      return cloneState(state);
    },
  };
}
