import { onScopeDispose, shallowRef, watch } from "vue";
import {
  createRealtimeClient, getPowerXHostSession,
  type RealtimeClient, type RealtimeSubscription, type RealtimeSubscriptionRequest,
} from "@artisan-cloud/plugin-framework-client";
import { useApiClient } from "~/composables/api/_client";
import { useAuth } from "~/composables/useAuth";
import { useUserStore } from "~/stores/user";
import { PLUGIN_ID } from "~/utils/powerx-bridge";
import { resolveFrontendRuntimeMode } from "~/utils/runtime-mode";

const clients = new WeakMap<object, { client: RealtimeClient; users: number }>();

/** Call from setup. Return an empty list while the page has no active selection. */
export function useRealtimeSubscription(
  topics: () => readonly string[],
  callbacks: Omit<RealtimeSubscriptionRequest, "topics"> & { onIdentityChanged?(): void },
) {
  if (typeof window === "undefined") return;
  const app = useNuxtApp();
  const config = useRuntimeConfig().public;
  const user = useUserStore();
  const auth = useAuth();
  const api = useApiClient();
  const insidePowerX = resolveFrontendRuntimeMode().insidePowerX;
  const host = insidePowerX ? getPowerXHostSession(PLUGIN_ID) : null;
  const hostIdentity = shallowRef<{ tenantUuid?: string | null; memberUuid?: string | null; sessionId: string; epoch: number }>();
  let pending = false;
  let shared = clients.get(app);
  if (!shared) {
    shared = { users: 0, client: createRealtimeClient({
      pluginId: PLUGIN_ID, insidePowerX, apiClient: api.client, apiBaseURL: api.baseURL,
      // Hosted paths come from the plugin API. A WS origin only selects the server.
      wsBaseURL: String(config.pxWsBaseUrl || config.wsOrigin || "") || undefined,
      wsPath: insidePowerX ? undefined : String(config.wsUrl || config.wsPath || "/api/ws"),
    }) };
    clients.set(app, shared);
  }
  shared.users++;
  const { client } = shared;
  const stopHost = host?.subscribe(state => {
    if (state.status === "applying") return;
    const ready = host.getReadySnapshot();
    if (!ready) hostIdentity.value = undefined;
    else if (pending || ready.epoch !== hostIdentity.value?.epoch) {
      hostIdentity.value = { ...ready.identity, sessionId: ready.sessionId, epoch: ready.epoch };
    }
  });
  let lease: RealtimeSubscription | undefined;
  let identity = "";
  const stop = watch(() => ({
    tenantUuid: host ? hostIdentity.value?.tenantUuid : user.currentTenantUuid,
    memberUuid: host ? hostIdentity.value?.memberUuid : user.currentMemberUuid,
    token: host ? undefined : auth.token.value,
    sessionId: host ? hostIdentity.value?.sessionId : user.currentUserUuid,
    topics: [...topics()],
  }), next => {
    pending = !!host && !host.getReadySnapshot();
    const key = JSON.stringify([next.tenantUuid, next.memberUuid, next.sessionId]);
    const changed = identity && identity !== key;
    identity = key;
    if (changed) callbacks.onIdentityChanged?.();
    if (!host) client.setContext({
      tenantUuid: next.tenantUuid || "", memberUuid: next.memberUuid || "",
      token: next.token || "", sessionId: next.sessionId || "",
    });
    const previous = lease;
    lease = undefined;
    try {
      const selected = topics().filter(t => t.trim());
      if (next.tenantUuid && next.memberUuid && (host ? !pending : next.token) && selected.length) {
        lease = client.subscribe({ ...callbacks, topics: selected });
      }
    } finally { previous?.dispose(); }
  }, { immediate: true, flush: "sync" });
  onScopeDispose(() => {
    stop();
    stopHost?.();
    lease?.dispose();
    if (--shared.users === 0) {
      clients.delete(app);
      client.close();
    }
  });
}
