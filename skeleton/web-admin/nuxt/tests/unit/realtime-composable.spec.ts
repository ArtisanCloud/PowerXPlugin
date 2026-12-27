import { afterEach, expect, it, vi } from "vitest";
import { getPowerXHostSession } from "@artisan-cloud/plugin-framework-client";
import { effectScope, reactive, ref } from "vue";
import { useRealtimeSubscription } from "~/composables/useRealtimeSubscription";

let embedded = false;
const post = vi.fn(async (_path, body) => ({ data: { ok: true, topics: body.topics } }));
const user = reactive({ currentTenantUuid: "t1", currentMemberUuid: "m1", currentUserUuid: "u" });
const token = ref("token");
vi.mock("~/stores/user", () => ({ useUserStore: () => user }));
vi.mock("~/composables/useAuth", () => ({ useAuth: () => ({ token }) }));
vi.mock("~/utils/powerx-bridge", () => ({ PLUGIN_ID: "test.plugin" }));
vi.mock("~/utils/runtime-mode", () => ({ resolveFrontendRuntimeMode: () => ({ insidePowerX: embedded }) }));
vi.mock("~/composables/api/_client", () => ({
  useApiClient: () => ({ baseURL: embedded ? "/_p/test.plugin/api/v1" : "/api/v1", client: { post } }),
}));

const sockets: Socket[] = [];
class Socket {
  readyState = 0;
  sent: any[] = [];
  onopen?: () => void;
  onclose?: (event: { code: number }) => void;
  onmessage?: (event: { data: string }) => void;
  constructor(readonly url: string) { sockets.push(this); }
  addEventListener() {}
  send(raw: string) { this.sent.push(JSON.parse(raw)); }
  close() { this.readyState = 3; }
  open() {
    this.readyState = 1;
    this.onopen?.();
    this.receive({ type: "ack", payload: { message: "subscribed", topics: this.sent[0].topics } });
  }
  receive(data: unknown) { this.onmessage?.({ data: JSON.stringify(data) }); }
}
const scopes = [effectScope(), effectScope()];
afterEach(() => {
  scopes.forEach(s => s.stop());
  sockets.length = 0;
  post.mockClear();
  embedded = false;
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("app_shared_scope_dispose_and_identity", async () => {
  vi.useFakeTimers();
  const app = {};
  vi.stubGlobal("useNuxtApp", () => app);
  vi.stubGlobal("useRuntimeConfig", () => ({ public: {} }));
  vi.stubGlobal("window", { location: { origin: "https://realtime.test" } });
  vi.stubGlobal("WebSocket", Socket);
  const selected = ref(["a"]);
  const event = vi.fn();
  const clear = vi.fn(() => { selected.value = []; });
  scopes[0].run(() => useRealtimeSubscription(() => ["a"], {}));
  scopes[1].run(() => useRealtimeSubscription(() => selected.value, { onEvent: event, onIdentityChanged: clear }));
  await vi.advanceTimersByTimeAsync(200);
  expect(post).toHaveBeenCalledTimes(1);
  sockets[0].open();
  scopes[0].stop();
  expect(sockets[0].readyState).toBe(1);
  selected.value = ["b"];
  selected.value = ["c"];
  await vi.advanceTimersByTimeAsync(500);
  expect(post).toHaveBeenCalledTimes(2);
  expect(post.mock.calls[1][1].topics).toEqual(["c"]);
  user.currentTenantUuid = "t2";
  expect(clear).toHaveBeenCalledOnce();
  expect(sockets[0].readyState).toBe(3);
  sockets[0].receive({ type: "event", topic: "a" });
  expect(event).not.toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(500);
  expect(post).toHaveBeenCalledTimes(2);
  selected.value = ["d"];
  await vi.advanceTimersByTimeAsync(500);
  expect(post.mock.calls[2][1].tenant_uuid).toBe("t2");
  sockets[1].open();
  sockets[1].receive({ type: "event", topic: "d" });
  expect(event).toHaveBeenCalledOnce();
  scopes[1].stop();
  expect(sockets[1].readyState).toBe(3);
  expect(vi.getTimerCount()).toBe(0);
});


it("host_uses_verified_identity_and_protected_route_after_disconnect", async () => {
  vi.useFakeTimers();
  embedded = true;
  vi.stubGlobal("useNuxtApp", () => ({}));
  vi.stubGlobal("useRuntimeConfig", () => ({ public: { wsPath: "/api/ws", pxWsBaseUrl: "https://gateway.test" } }));
  vi.stubGlobal("window", { location: { origin: "https://frame.test" } });
  vi.stubGlobal("WebSocket", Socket);
  const host = getPowerXHostSession("test.plugin");
  const scope = effectScope();
  const onRecovered = vi.fn();
  const onEvent = vi.fn();
  try {
    scope.run(() => useRealtimeSubscription(() => ["a"], { onRecovered, onEvent }));
    await vi.advanceTimersByTimeAsync(300);
    expect(post).not.toHaveBeenCalled();
    await host.apply({
      source: "powerx", type: "auth-token", protocolVersion: 2, pluginId: "test.plugin",
      instanceId: "frame", sequence: 1, sessionId: "verified", revision: 1,
      accessToken: "host-access", tokenType: "Bearer", expiresAt: Date.now() + 60_000,
      expiresIn: 60, scope: "powerx", tenantUuid: "host-tenant",
    }, {
      readContext: async () => ({}),
      validateContext: () => ({ tenantUuid: "host-tenant", memberUuid: "host-member" }),
      commitContext() {}, clearContext() {},
    });
    post.mockImplementation(async (_, body) => ({ data: {
      ok: true, topics: body.topics, expires_at: new Date(Date.now() + 60_000).toISOString(),
    } }));
    await vi.advanceTimersByTimeAsync(200);
    sockets[0].open();
    sockets[0].close();
    sockets[0].onclose?.({ code: 1006 });
    await vi.advanceTimersByTimeAsync(1200);
    expect(post).toHaveBeenCalledTimes(2);
    expect(sockets).toHaveLength(2);
    for (const socket of sockets) {
      const url = new URL(socket.url);
      expect(url.origin + url.pathname).toBe("wss://gateway.test/_p/test.plugin/api/v1/ws");
      expect(url.searchParams.get("authorization")).toBe("Bearer host-access");
      expect(url.searchParams.get("tenant_uuid")).toBe("host-tenant");
    }
    expect(onRecovered).not.toHaveBeenCalled();
    sockets[1].open();
    expect(onRecovered).toHaveBeenCalledOnce();
    sockets[0].receive({ type: "event", topic: "a" });
    sockets[1].receive({ type: "event", topic: "a" });
    expect(onEvent).toHaveBeenCalledOnce();
    host.invalidate("PLUGIN_AUTH_REQUIRED");
    expect(sockets[1].readyState).toBe(3);
    await vi.advanceTimersByTimeAsync(3000);
    expect(post).toHaveBeenCalledTimes(2);
  } finally { scope.stop(); }
});
