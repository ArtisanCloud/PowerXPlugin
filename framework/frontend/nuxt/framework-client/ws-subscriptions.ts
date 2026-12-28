import { createGrantRequest, statusOf, type RealtimeGrantOptions } from "./ws-grant";
import { createPluginWsClient, type PluginWsBusMessage, type PluginWsOptions } from "./ws";

export interface RealtimeSubscriptionOptions extends RealtimeGrantOptions {
  ackTimeoutMs?: number;
  reconnectIntervalMs?: number;
  maxReconnectAttempts?: number;
  wsBaseURL?: string;
  wsPath?: string;
}

export interface RealtimeSubscriptionRequest {
  topics: readonly string[];
  onConnected?(): void;
  onWelcome?(): void;
  onSubscribeSent?(requestId: string): void;
  onSubscribed?(topics: readonly string[], requestId?: string): void;
  onEvent?(event: PluginWsBusMessage): void;
  onDisconnected?(): void;
  onRecovered?(signal: AbortSignal): void | Promise<void>;
  onRecoveryRequired?(signal: AbortSignal): void | Promise<void>;
  onPermissionDenied?(error: unknown): void;
  onError?(error: unknown): void;
}
export interface RealtimeSubscription { dispose(): void }

type Lease = {
  request: RealtimeSubscriptionRequest;
  topics: string[];
  connected: boolean;
  ready: boolean;
  recovering: boolean;
  refresh?: AbortController;
};
type Timer = ReturnType<typeof setTimeout>;

// One manager per identity epoch. No callbacks or grants survive its disposal.
export function createSubscriptions(options: PluginWsOptions & RealtimeSubscriptionOptions) {
  let grant = createGrantRequest(options);
  let suspended = false;
  const transport = createPluginWsClient(options);
  const leases = new Set<Lease>();
  const expires = new Map<string, number>();
  const refreshAt = new Map<string, number>();
  const pending = new Map<string, { id: string; timer: Timer }>();
  const acknowledged = new Set<string>();
  let socket: WebSocket | undefined;
  let batch: { topics: string[]; controller: AbortController } | undefined;
  let debounce: Timer | undefined;
  let renewal: Timer | undefined;
  let reconnect: Timer | undefined;
  let opening: Timer | undefined;
  let offline = false;
  function online() {
    offline = false;
    if (leases.size) schedule(0);
  }
  let attempts = 0;
  let serial = 0;

  const wanted = () => new Set([...leases].flatMap(l => l.topics));
  const valid = (topic: string) => (expires.get(topic) ?? 0) > Date.now();
  const timeout = options.ackTimeoutMs ?? 10_000;
  function forget(topic: string) {
    clearTimeout(pending.get(topic)?.timer);
    pending.delete(topic);
    acknowledged.delete(topic);
    expires.delete(topic);
    refreshAt.delete(topic);
  }
  function reset() {
    clearTimeout(debounce);
    clearTimeout(renewal);
    clearTimeout(opening);
    batch?.controller.abort();
    batch = undefined;
    const previous = socket;
    socket = undefined;
    previous?.close();
    expires.forEach((_, topic) => forget(topic));
  }
  function close() {
    if (offline) window.removeEventListener("online", online);
    offline = false;
    clearTimeout(reconnect);
    reconnect = undefined;
    attempts = 0;
    for (const lease of leases) lease.refresh?.abort();
    leases.clear();
    reset();
  }
  function invoke(l: Lease, callback: () => void | Promise<void>) {
    if (!leases.has(l)) return;
    const signal = l.refresh?.signal;
    const failed = (error: unknown) => {
      if (leases.has(l) && !signal?.aborted) l.request.onError?.(error);
    };
    try { Promise.resolve(callback()).catch(failed); } catch (error) { failed(error); }
  }
  function fail(error: unknown, topics?: string[], denied = statusOf(error) === 403) {
    const affected = [...leases].filter(l => !topics || l.topics.some(t => topics.includes(t)));
    for (const l of affected) {
      leases.delete(l);
      l.refresh?.abort();
    }
    releaseUnused();
    for (const { request } of affected) {
      if (denied && request.onPermissionDenied) request.onPermissionDenied(error);
      else request.onError?.(error);
    }
  }
  function disconnected(pause = false) {
    reset();
    if (!leases.size) return;
    if (pause) {
      suspended = true;
      clearTimeout(reconnect);
      reconnect = undefined;
    } else if (typeof navigator !== "undefined" && navigator.onLine === false) {
      offline = true;
      window.addEventListener("online", online, { once: true });
    } else {
      if (attempts >= (options.maxReconnectAttempts ?? 8)) return fail(new Error("WS_RECONNECT_EXHAUSTED"));
      const wait = Math.min(30_000, (options.reconnectIntervalMs ?? 1000) * 2 ** attempts++);
      reconnect = setTimeout(() => { reconnect = undefined; void reconcile(); }, wait);
    }
    for (const l of [...leases]) {
      l.refresh?.abort();
      l.refresh = undefined;
      l.ready = false;
      if (!l.connected) continue;
      l.connected = false;
      l.recovering = true;
      invoke(l, () => l.request.onDisconnected?.());
    }
  }
  function notify(requestId?: string) {
    for (const l of [...leases]) {
      if (!l.connected) {
        l.connected = true;
        invoke(l, () => l.request.onConnected?.());
      }
      if (l.ready || !l.topics.every(t => acknowledged.has(t) && valid(t))) continue;
      attempts = 0;
      l.ready = true;
      invoke(l, () => l.request.onSubscribed?.([...l.topics], requestId));
      if (l.recovering && leases.has(l)) {
        l.recovering = false;
        const { signal } = l.refresh = new AbortController();
        invoke(l, () => l.request.onRecoveryRequired?.(signal));
        invoke(l, () => l.request.onRecovered?.(signal));
      }
    }
  }
  function receive(data: string) {
    let frame: PluginWsBusMessage;
    try { frame = JSON.parse(data); } catch { return fail(new Error("WS_FRAME_INVALID")); }
    const payload = frame?.payload;
    if (frame?.type === "welcome") {
      for (const l of [...leases]) invoke(l, () => l.request.onWelcome?.());
    }
    if (frame?.type === "error") {
      const code = String(payload?.code || frame.message || "");
      const denied = ["permission_denied", "REALTIME_GRANT_REQUIRED", "WSBUS_FORBIDDEN", "IAM_WS_TOPIC_FORBIDDEN", "IAM_WS_IDENTITY_REVOKED", "WS_TOPIC_FORBIDDEN", "WSBUS_TOPIC_FORBIDDEN", "REALTIME_TOPIC_FORBIDDEN"].includes(code);
      const topics = payload?.req_id
        ? [...pending].filter(([, item]) => item.id === payload.req_id).map(([topic]) => topic)
        : frame.topic ? [frame.topic] : undefined;
      return fail(frame, topics, denied);
    }
    if (frame?.type === "ack") {
      const action = payload?.message ?? frame.message;
      if (!["subscribed", "WSBUS_SUBSCRIBED"].includes(action) || payload?.ok === false ||
          !Array.isArray(payload?.topics)) return;
      for (const topic of payload.topics) {
        const item = pending.get(topic);
        if (!item || (payload.req_id && item.id !== payload.req_id) || !valid(topic)) continue;
        clearTimeout(item.timer);
        pending.delete(topic);
        acknowledged.add(topic);
      }
      notify(payload.req_id ?? frame.request_id);
    }
    if (frame?.type === "event" && frame.topic && acknowledged.has(frame.topic) && valid(frame.topic)) {
      for (const l of [...leases]) {
        if (l.topics.includes(frame.topic)) invoke(l, () => l.request.onEvent?.(frame));
      }
    }
  }

  function sync() {
    const topics = [...wanted()].filter(t => valid(t) && !pending.has(t) && !acknowledged.has(t));
    if (!socket && topics.length) {
      let current: WebSocket;
      try { current = socket = transport.connect(); }
      catch (error) { return fail(error); }
      opening = setTimeout(disconnected, timeout);
      current.onopen = () => {
        if (socket !== current) return;
        clearTimeout(opening);
        sync();
      };
      current.onmessage = event => { if (socket === current) receive(event.data); };
      current.onclose = event => {
        if (socket !== current) return;
        if (event.code === 4403 || event.code === 1008 || event.reason === "IAM_WS_IDENTITY_REVOKED") return fail(event, undefined, true);
        if (event.code === 4401) { options.onSessionError?.(event); return fail(event); }
        disconnected();
      };
    }
    if (socket?.readyState !== 1) return;
    if (topics.length) {
      const id = String(++serial);
      for (const topic of topics) {
        const timer = setTimeout(() => fail(new Error("WS_ACK_TIMEOUT"), [topic]), timeout);
        pending.set(topic, { id, timer });
      }
      socket.send(JSON.stringify({ type: "subscribe", topics, req_id: id }));
      for (const l of [...leases]) {
        if (l.topics.some(t => topics.includes(t))) invoke(l, () => l.request.onSubscribeSent?.(id));
      }
    }
    notify();
  }

  function schedule(ms = options.debounceMs ?? 150) {
    clearTimeout(debounce);
    debounce = setTimeout(() => void reconcile(), ms);
  }
  async function reconcile() {
    if (suspended || batch || reconnect || offline || !leases.size) return;
    const topics = [...wanted()].filter(t => (refreshAt.get(t) ?? 0) <= Date.now());
    if (!topics.length) { sync(); return; }
    const controller = new AbortController();
    batch = { topics, controller };
    try {
      const until = await grant(topics, controller.signal);
      if (controller.signal.aborted) return;
      const keep = wanted();
      const now = Date.now();
      const lead = Math.min(5000, Math.floor((until - now) / 10));
      for (const t of topics) {
        if (!keep.has(t)) continue;
        // A grant capped by the session may return the same deadline. Do not spin.
        const previous = expires.get(t);
        if (previous !== undefined && previous <= now) {
          for (const l of leases) {
            if (l.ready && l.topics.includes(t)) { l.ready = false; l.recovering = true; }
          }
        }
        refreshAt.set(t, previous && until <= previous ? until : until - lead);
        expires.set(t, until);
      }
    } catch (error) {
      if (controller.signal.aborted) return;
      const auth = statusOf(error) === 401;
      if (auth) options.onSessionError?.(error);
      fail(error, auth ? undefined : topics);
    } finally {
      if (batch?.controller === controller) {
        batch = undefined;
        sync();
        if ([...wanted()].some(t => !valid(t))) schedule();
        clearTimeout(renewal);
        const next = Math.min(...refreshAt.values());
        if (Number.isFinite(next)) renewal = setTimeout(() => void reconcile(), Math.max(1, Math.min(2_147_483_647, next - Date.now())));
      }
    }
  }
  function releaseUnused() {
    if (!leases.size) return close();
    const keep = wanted();
    if (batch && batch.topics.some(t => !keep.has(t))) {
      batch.controller.abort();
      batch = undefined;
      schedule();
    }
    const removed = [...expires.keys()].filter(t => !keep.has(t));
    removed.forEach(forget);
    if (removed.length && socket?.readyState === 1) {
      socket.send(JSON.stringify({ type: "unsubscribe", topics: removed }));
    }
  }
  return {
    close,
    pause() { disconnected(true); },
    resume(token: string) {
      grant = createGrantRequest({ ...options, token });
      suspended = false;
      if (leases.size) schedule(0);
    },
    subscribe(request: RealtimeSubscriptionRequest): RealtimeSubscription {
      const topics = [...new Set(request.topics.map(t => t.trim()).filter(Boolean))];
      if (!topics.length) throw new Error("WS_TOPICS_REQUIRED");
      const lease: Lease = { request, topics, connected: false, ready: false, recovering: false };
      leases.add(lease);
      schedule();
      return { dispose() {
        if (!leases.delete(lease)) return;
        lease.refresh?.abort();
        releaseUnused();
      } };
    },
  };
}
