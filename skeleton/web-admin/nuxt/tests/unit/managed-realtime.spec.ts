import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRealtimeClient, createPluginWsClient, createPluginWsBusClient, getPowerXHostSession, type RealtimeClient, type RealtimeClientOptions } from "../../../../../framework/frontend/nuxt/framework-client";

const sockets: Socket[] = [];
class Socket {
  readyState = 0;
  sent: any[] = [];
  onopen?: () => void;
  onmessage?: (message: { data: string }) => void;
  onclose?: (event: { code: number }) => void;
  constructor(readonly url: string) { sockets.push(this); }
  addEventListener() {}
  open() { this.readyState = 1; this.onopen?.(); }
  close(code = 1000) { this.readyState = 3; this.onclose?.({ code }); }
  send(frame: string) { this.sent.push(JSON.parse(frame)); }
  receive(frame: unknown) { this.onmessage?.({ data: JSON.stringify(frame) }); }
  ack(...topics: string[]) { this.receive({ type: "ack", message: "subscribed", payload: { topics } }); }
  event(topic: string) { this.receive({ type: "event", topic }); }
}

const advance = (ms = 20) => vi.advanceTimersByTimeAsync(ms);
const granted = (topics: string[], ttl = 60_000) => ({
  data: { topics, ok: true, expires_at: new Date(Date.now() + ttl).toISOString() },
});
let client: RealtimeClient;
let sequence = 0;
const post = vi.fn();
function start(extra: Partial<RealtimeClientOptions> = {}) {
  client = createRealtimeClient({
    pluginId: "fixture." + ++sequence, insidePowerX: false,
    tenantUuid: "tenant", memberUuid: "member", token: "token",
    apiClient: { post }, debounceMs: 20, minGrantIntervalMs: 0,
    reconnectIntervalMs: 20, retryBaseMs: 10, maxGrantRetries: 2, ...extra,
  });
}
beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("window", { location: { origin: "https://example.test" } });
  vi.stubGlobal("WebSocket", Socket);
  post.mockReset().mockImplementation(async (_, { topics }) => granted(topics));
  start();
});
afterEach(() => {
  client.close();
  sockets.length = 0;
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("managed realtime", () => {
  it.each([6, 10])("switch_%i", async count => {
    let previous;
    for (let i = 1; i <= count; i++) {
      const current = client.subscribe({ topics: ["session." + i] });
      previous?.dispose();
      previous = current;
      await advance(5);
    }
    await advance();
    expect(post).toHaveBeenCalledTimes(1);
    expect(post.mock.calls[0][1].topics).toEqual(["session." + count]);
    sockets[0].open();
    expect(sockets[0].sent[0].topics).toEqual(["session." + count]);
  });
  it("coalesce_pending_and_release_last_reference", async () => {
    let complete!: () => void;
    post.mockImplementationOnce(() => new Promise(resolve => { complete = () => resolve(granted(["a", "b"])); }));
    const first = client.subscribe({ topics: [" a ", "a", "b"] });
    await advance();
    const event = vi.fn();
    const second = client.subscribe({ topics: ["a"], onEvent: event });
    await advance();
    complete();
    await advance();
    const ws = sockets[0];
    ws.open();
    expect(post).toHaveBeenCalledTimes(1);
    expect(ws.sent).toHaveLength(1);
    ws.ack("a", "b");
    first.dispose();
    first.dispose();
    expect(ws.sent[1]).toMatchObject({ type: "unsubscribe", topics: ["b"] });
    ws.event("b");
    ws.event("a");
    expect(event).toHaveBeenCalledTimes(1);
    second.dispose();
    expect(ws.readyState).toBe(3);
    await advance(120_000);
    expect(post).toHaveBeenCalledTimes(1);
  });
  it("cancel_before_and_during_http", async () => {
    client.subscribe({ topics: ["a"] }).dispose();
    await advance();
    expect(post).not.toHaveBeenCalled();
    let complete!: () => void;
    post.mockImplementationOnce(() => new Promise(resolve => { complete = () => resolve(granted(["b"])); }));
    const lease = client.subscribe({ topics: ["b"] });
    await advance();
    lease.dispose();
    expect(post.mock.calls[0][2].signal.aborted).toBe(true);
    complete();
    await advance();
    expect(sockets).toHaveLength(0);
  });
  it.each([401, 403])("terminal_%i", async status => {
    const onSessionError = vi.fn(), onPermissionDenied = vi.fn();
    start({ onSessionError });
    post.mockRejectedValue({ response: { status } });
    client.subscribe({ topics: ["a"], onPermissionDenied });
    await advance(120_000);
    expect(post).toHaveBeenCalledTimes(1);
    expect(onSessionError).toHaveBeenCalledTimes(status === 401 ? 1 : 0);
    expect(onPermissionDenied).toHaveBeenCalledTimes(status === 403 ? 1 : 0);
  });
  it.each(["seconds", "date"])("retry_after_%s", async kind => {
    vi.setSystemTime(new Date("2026-12-27T00:00:00Z"));
    const value = kind === "date" ? new Date(Date.now() + 2000).toUTCString() : "2";
    post.mockRejectedValueOnce({ response: { status: 429, headers: new Headers({ "Retry-After": value }) } });
    client.subscribe({ topics: ["a"] });
    await advance(kind === "date" ? 1999 : 2019);
    expect(post).toHaveBeenCalledTimes(1);
    await advance(1);
    expect(post).toHaveBeenCalledTimes(2);
    expect(sockets).toHaveLength(1);
  });
  it.each([429, 0])("bounded_%i", async status => {
    const onError = vi.fn();
    post.mockRejectedValue(status ? { status } : new TypeError());
    client.subscribe({ topics: ["a"], onError });
    await advance(60_000);
    expect(post).toHaveBeenCalledTimes(3);
    expect(onError).toHaveBeenCalledOnce();
  });
  it("expiry_and_revocation", async () => {
    const onPermissionDenied = vi.fn(), onEvent = vi.fn();
    post.mockResolvedValueOnce(granted(["a"], 500)).mockRejectedValueOnce({ status: 403 });
    client.subscribe({ topics: ["a"], onPermissionDenied, onEvent });
    await advance();
    sockets[0].open();
    sockets[0].ack("a");
    await advance(480);
    expect(post).toHaveBeenCalledTimes(2);
    expect(onPermissionDenied).toHaveBeenCalledOnce();
    sockets[0].event("a");
    expect(onEvent).not.toHaveBeenCalled();
  });
  it("recover_after_all_ack_once", async () => {
    const onRecovered = vi.fn(), onRecoveryRequired = vi.fn(), onDisconnected = vi.fn(), onSubscribed = vi.fn();
    const lease = client.subscribe({ topics: ["a", "b"], onSubscribed, onDisconnected, onRecovered, onRecoveryRequired });
    await advance();
    sockets[0].open();
    sockets[0].ack("a", "b");
    sockets[0].close(1006);
    await advance();
    expect(onDisconnected).toHaveBeenCalledOnce();
    const ws = sockets[1];
    ws.open();
    ws.receive({ type: "ack", payload: { message: "unsubscribed", topics: ["b"] } });
    ws.receive({ type: "ack", payload: { message: "subscribed", topics: ["a"], req_id: ws.sent[0].req_id } });
    ws.receive({ type: "ack", payload: { message: "subscribed", topics: ["b"], req_id: "old" } });
    expect(onRecovered).not.toHaveBeenCalled();
    ws.receive({ type: "ack", message: "WSBUS_SUBSCRIBED", payload: { topics: ["b"] } });
    ws.ack("a", "b");
    expect(onSubscribed).toHaveBeenCalledTimes(2);
    expect(onRecovered).toHaveBeenCalledOnce();
    expect(onRecoveryRequired).toHaveBeenCalledOnce();
    lease.dispose();
    expect(onRecovered.mock.calls[0][0].aborted).toBe(true);
  });
  it.each(["tenantUuid", "memberUuid", "sessionId", "token"])("invalidate_%s", async key => {
    const old = vi.fn(), current = vi.fn();
    client.subscribe({ topics: ["a"], onEvent: old });
    await advance();
    sockets[0].open();
    sockets[0].ack("a");
    client.setContext({ ...client.getContext(), [key]: "other" });
    client.subscribe({ topics: ["a"], onEvent: current });
    await advance();
    sockets[1].open();
    sockets[1].ack("a");
    sockets[0].event("a");
    sockets[1].event("a");
    expect(old).not.toHaveBeenCalled();
    expect(current).toHaveBeenCalledOnce();
    expect(post).toHaveBeenCalledTimes(2);
  });
  it("ack_timeout", async () => {
    const onError = vi.fn();
    client.subscribe({ topics: ["a"], onError });
    await advance();
    sockets[0].open();
    await advance(10_000);
    expect(onError).toHaveBeenCalledOnce();
    expect(sockets[0].readyState).toBe(3);
  });
  it("offline_resume_waits_for_online", async () => {
    const online = new EventTarget();
    vi.stubGlobal("window", Object.assign(online, { location: { origin: "https://example.test" } }));
    vi.stubGlobal("navigator", { onLine: false });
    const onRecovered = vi.fn();
    client.subscribe({ topics: ["a"], onRecovered });
    await advance();
    sockets[0].open();
    sockets[0].ack("a");
    sockets[0].close(1006);
    await advance(600_000);
    expect(post).toHaveBeenCalledOnce();
    online.dispatchEvent(new Event("online"));
    await advance(1);
    sockets[1].open();
    expect(onRecovered).not.toHaveBeenCalled();
    sockets[1].ack("a");
    expect(onRecovered).toHaveBeenCalledOnce();
  });
  it("ws_permission_denied_stops_reconnect", async () => {
    const onPermissionDenied = vi.fn();
    client.subscribe({ topics: ["a"], onPermissionDenied });
    await advance();
    sockets[0].open();
    sockets[0].receive({ type: "error", payload: { code: "permission_denied", req_id: sockets[0].sent[0].req_id } });
    await advance(120_000);
    expect(onPermissionDenied).toHaveBeenCalledOnce();
    expect(post).toHaveBeenCalledOnce();
    expect(sockets).toHaveLength(1);
  });
  it("native_grant_path_and_standalone_idle", async () => {
    const fetch = vi.fn().mockResolvedValue(Response.json({ data: { ok: true, topics: ["a"] } }));
    vi.stubGlobal("fetch", fetch);
    start({ apiClient: undefined });
    client.subscribe({ topics: ["a"] });
    await advance();
    expect(fetch).toHaveBeenCalledWith("/api/v1/admin/runtime/ws-bus/grant", expect.objectContaining({ method: "POST" }));
    sockets[0].open();
    sockets[0].ack("a");
    await advance(600_000);
    expect(fetch).toHaveBeenCalledOnce();
  });
  it("partial_grant_fails_closed", async () => {
    const onError = vi.fn();
    post.mockResolvedValueOnce(granted(["a"]));
    client.subscribe({ topics: ["a", "b"], onError });
    await advance();
    expect(onError).toHaveBeenCalledOnce();
    expect(sockets).toHaveLength(0);
  });
  it.each([
    [{}, "wss://example.test/api/ws"],
    [{ apiBaseURL: "http://localhost:8080/api/v1/" }, "ws://localhost:8080/api/ws"],
    [{ apiBaseURL: "/proxy/api/v1" }, "wss://example.test/proxy/api/ws"],
    [{ wsBaseURL: "https://local.test", wsPath: "custom/ws" }, "wss://local.test/custom/ws"],
  ] as const)("standalone_endpoint_%j", (options, expected) => {
    expect(createPluginWsClient({ pluginId: "fixture", insidePowerX: false, ...options }).buildURL()).toBe(expected);
  });
  it.each(["/api/v1", "/api/ws", "/_p/other/api/v1", "/_p/fixture/api/ws",
    "/_p/fixture/api/v1?unexpected=1", "/_p/fixture/api/v1/../../../../api/v1"])(
    "reject_unprotected_base_%s", apiBaseURL => {
      expect(() => createPluginWsClient({ pluginId: "fixture", insidePowerX: true, apiBaseURL }).connect())
        .toThrow("REALTIME_PLUGIN_ENDPOINT_REQUIRED");
      expect(sockets).toHaveLength(0);
    });
  it("host_grant_renewals_keep_one_connection_without_recovery_reads", async () => {
    const pluginId = "fixture.lease";
    await getPowerXHostSession(pluginId).apply({
      source: "powerx", type: "auth-token", protocolVersion: 2, pluginId, instanceId: "frame",
      sequence: 1, sessionId: "session", revision: 1, accessToken: "access",
      tokenType: "Bearer", expiresAt: Date.now() + 240_000, expiresIn: 240, scope: "powerx", tenantUuid: "t",
    }, {
      readContext: async () => ({}), validateContext: () => ({ tenantUuid: "t", memberUuid: "m" }),
      commitContext() {}, clearContext() {},
    });
    start({ pluginId, insidePowerX: true });
    const onRecovered = vi.fn(), onRecoveryRequired = vi.fn(), onEvent = vi.fn();
    client.subscribe({ topics: ["a"], onRecovered, onRecoveryRequired, onEvent });
    await advance();
    const ws = sockets[0];
    ws.open();
    ws.ack("a");
    await advance(54_999);
    expect(post).toHaveBeenCalledOnce();
    await advance(1);
    expect(post).toHaveBeenCalledTimes(2);
    await advance(75_000);
    expect(post).toHaveBeenCalledTimes(3);
    expect(sockets).toHaveLength(1);
    expect(ws.sent).toHaveLength(1);
    ws.event("a");
    expect(onEvent).toHaveBeenCalledOnce();
    expect(onRecovered).not.toHaveBeenCalled();
    expect(onRecoveryRequired).not.toHaveBeenCalled();
  });
  it("host_refresh_pauses_until_verified_and_never_replays_across_members", async () => {
    const pluginId = "fixture.host";
    const host = getPowerXHostSession(pluginId);
    const update = (sequence: number, memberUuid: string) => host.apply({
      source: "powerx", type: "auth-token", protocolVersion: 2, pluginId, instanceId: "frame",
      sequence, sessionId: "session", revision: sequence, accessToken: "access-" + sequence,
      tokenType: "Bearer", expiresAt: Date.now() + 60_000, expiresIn: 60, scope: "powerx", tenantUuid: "t",
    }, {
      readContext: async () => ({}), validateContext: () => ({ tenantUuid: "t", memberUuid }),
      commitContext() {}, clearContext() {},
    });
    await update(1, "first");
    const apiBaseURL = "/_p/" + pluginId + "/api/v1";
    const hosted = { pluginId, insidePowerX: true, apiBaseURL, wsPath: "/api/ws" };
    const wrong = createRealtimeClient({ ...hosted, apiBaseURL: "/api/v1", apiClient: { post } });
    expect(() => wrong.subscribe({ topics: ["a"] })).toThrow("REALTIME_PLUGIN_ENDPOINT_REQUIRED");
    wrong.close();
    const bus = createPluginWsBusClient({ ...hosted, buildURL: () => "wss://example.test/api/ws" });
    expect(() => bus.connect()).toThrow("REALTIME_PLUGIN_ENDPOINT_REQUIRED");
    bus.disconnect();
    expect(post).not.toHaveBeenCalled();
    expect(sockets).toHaveLength(0);
    for (const [overrides, origin] of [
      [{}, "wss://example.test"],
      [{ hostBaseURL: "http://localhost:8077" }, "ws://localhost:8077"],
      [{ apiBaseURL: "https://plugins.test" + apiBaseURL + "/" }, "wss://plugins.test"],
      [{ wsBaseURL: "wss://gateway.test/api/ws" }, "wss://gateway.test"],
    ] as const) {
      const url = new URL(createPluginWsClient({ ...hosted, ...overrides }).buildURL());
      expect(url.origin + url.pathname).toBe(origin + apiBaseURL + "/ws");
      expect(url.searchParams.get("tenant_uuid")).toBe("t");
    }
    start(hosted);
    const onRecovered = vi.fn();
    client.subscribe({ topics: ["a"], onRecovered });
    await advance();
    sockets[0].open();
    sockets[0].ack("a");
    const refresh = update(2, "first");
    expect(sockets[0].readyState).toBe(3);
    expect(post).toHaveBeenCalledOnce();
    await refresh;
    await advance();
    expect(new URL(sockets[1].url).searchParams.get("authorization")).toBe("Bearer access-2");
    sockets[1].open();
    expect(onRecovered).not.toHaveBeenCalled();
    sockets[1].ack("a");
    expect(onRecovered).toHaveBeenCalledOnce();
    await update(3, "second");
    await advance(3000);
    expect(sockets[1].readyState).toBe(3);
    expect(post).toHaveBeenCalledTimes(2);
  });
});
