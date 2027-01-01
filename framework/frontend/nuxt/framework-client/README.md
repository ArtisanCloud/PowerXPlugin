# PowerX Plugin Framework Client

Pair Client `0.0.17` with Admin `0.0.17` and Go Framework `v0.0.33`. The AgentContext namespace exposes the 034 v1.0.2 contract, typed HTTP operations, review actions and event subscriptions. Keep the wire header at `powerx.agent-context/v1`. Read back the full change after rejecting proposals, including at revision zero. See the [integration guide](../../../../docs/guides/features/034-agent-project-context/guide.md).

The iframe bridge v2 supports managed topic subscriptions, coordinated grant renewal, protected host WebSocket URLs and recovery after the server acknowledges resubscription. Delegated Go plugins can opt into session-bound connections with `IdentityLifecycle.OpenSession`.

## Embedded authentication

Use the Core consumer on the iframe's own `window.PowerXBridgeClient`. The protocol must be v2. Never overwrite that object or register a parallel authentication message listener.

```ts
import {
  initPowerXBridge,
  getPowerXHostSession,
  createPowerXRouterNavigator,
} from '@artisan-cloud/plugin-framework-client';

const session = getPowerXHostSession(pluginId);
const bridge = initPowerXBridge({
  pluginId,
  onAuthToken: message => session.apply(message, {
    readContext: (candidate, signal) => readActualCoreContext(candidate, signal),
    validateContext: (context, candidate) => validateAndReturnIdentity(context, candidate),
    commitContext: (context, verified) => commitPluginContext(context, verified),
    clearContext: () => clearPluginOwnedCaches(),
  }),
  navigator: createPowerXRouterNavigator(router, appBaseURL, window.location.origin),
});
const stopRequester = session.setRequester(() => bridge.consumer.requestAuth());
// Dispose both registrations at the corresponding application lifecycle boundary.
```

`validateContext` returns `{ tenantUuid, memberUuid }` from verified Core context. Check enabled user status, current tenant and member UUID, membership, permission_codes and Root rules. Do not commit before validation. Original message fields remain in the snapshot; verified identity is a separate immutable field. Ordinary HTTP, WS and SSE use only verified state. Context validation requests use a current candidate snapshot for the fixed context endpoint.

Consume accessToken only. Do not use a refreshToken, host storage, backup Token, Cookie or scoped login/refresh/logout endpoint. The Core consumer sends applied/rejected after the returned Promise settles. A previous session cannot retry through a later login. 403 does not refresh. A cleared session can recover through an explicit new synchronization action.

Both `createPowerXApiFetchClient` and the native `usePluginApi` entrypoint use the shared session. Only HTTP 401 with a structured user-token expiry code (`IAM_CONTEXT_USER_SESSION_EXPIRED`, or the standalone user-token codes) permits one retry after a verified snapshot is received. `IAM_CONTEXT_USER_SESSION_INVALID` retires the plugin consumer state; service/proof failures do not clear it. Proof/service credential failures, ambiguous `IAM_UNAUTHORIZED`, unclassified 401, and 403 do not request host authentication. The native client retains the actual error response, body and trace headers. Embedded baseURL is `/_p/<pluginId>/api/v1`. Set Nuxt app.baseURL/NUXT_APP_BASE_URL to the actual plugin admin mount. Router navigation preserves query/hash, waits for Router and handles cancellation without a document reload.

## Standalone

Do not require the iframe consumer outside PowerX. Continue using the plugin's own authentication adapter. Frontend embedding is independent of backend Local/Delegated Provider mode.

## Adoption and verification

Copied authentication code in other plugins must be updated with the package; upgrading the dependency alone is insufficient. See the repository's `docs/contracts/plugin-session-bridge-v2.md` and `docs/guides/features/plugin-session-bridge-v2/guide.md` for Skeleton wiring and acceptance steps.

Contract tests use the Core injection script as a Node VM fixture and actual Vue Router memory history. These are not live browser acceptance. Real login, first refresh, multiple tabs, WS, images/downloads and browser history must be validated with the paired Core/plugin builds before declaring the integration accepted.

## Managed WS Bus subscriptions

Create a single client per plugin application. In Nuxt use the generated
`useRealtimeSubscription(() => sessionTopics.value, callbacks)` from setup.
It shares the client, observes identity and releases the lease on scope disposal.
For a custom adapter, supply the existing authenticated PowerX API client.

```ts
const realtime = createRealtimeClient({
  pluginId, tenantUuid, memberUuid, token, insidePowerX, apiBaseURL,
  apiClient: useApiClient().client,
  minGrantIntervalMs: 300, debounceMs: 150,
})
const subscription = realtime.subscribe({
  topics: sessionTopics,
  onEvent: handleSessionEvent,
  async onRecovered(signal) {
    const data = await readSessionSnapshot({ signal })
    if (!signal.aborted) replaceSessionSnapshot(data)
  },
  onPermissionDenied: showPermissionError,
  onError: showRealtimeError,
})
onBeforeUnmount(() => subscription.dispose())
```

In standalone mode the default WebSocket route is `/api/ws`. Set wsPath
only for an explicit standalone endpoint. In embedded mode the SDK derives
`/_p/<pluginId>/api/v1/ws` from the protected plugin API base. A missing
base uses the standard plugin path. A supplied Core base or a different
plugin is rejected before requesting a grant. An absolute API base selects
the origin, or use hostBaseURL for a relative base. wsBaseURL can override
the WS origin only. Use trusted deployment settings. Legacy buildURL
callbacks must target the protected path. The host session owns identity.

Use a ready host session in embedded mode. In standalone mode call
`setContext({tenantUuid, memberUuid, token, sessionId})` when the login changes.
The previous subscriptions are cancelled. Clear the view and declare the new
identity's topics. Call `close()` when the application exits. Do not reuse a
closed client. Outgoing tenant UUIDs are assertions only. The server remains
authoritative. An injected API adapter must honor AbortSignal, preserve HTTP
status and Retry-After, and leave transport retries disabled. Without it the
SDK uses fetch and reports 401 via onSessionError.

The SDK coalesces grants on POST /admin/runtime/ws-bus/grant relative to
apiBaseURL. Defaults are debounceMs 150, minGrantIntervalMs 300,
maxGrantRetries 3, retryBaseMs 500, maxRetryDelayMs 30000, ackTimeoutMs 10000,
reconnectIntervalMs 1000 and maxReconnectAttempts 8. A longer Retry-After stops
the retry loop and keeps the shared cooldown. Web Locks and localStorage share
the next allowed timestamp per origin/plugin/tenant/member. Without them the
limiter operates within the tab. Each tab still needs its own grant and socket.
Only explicitly subscribed topics are dispatched. A local no-expiry grant
lasts for the active subscription only. Delegated grants require expires_at.

onConnected reports the open transport. onSubscribed waits for all requested
topics. After onDisconnected the client reauthorizes and resubscribes.
onRecoveryRequired and onRecovered both run after the new ACKs. Choose one
for the snapshot read. The signal aborts on disconnect or disposal. The SDK
does not poll business APIs or replay history. A terminal error ends the lease.
On 403 wait for an explicit permission change before subscribing again.
The existing connectWS/createWSBus and SSE APIs remain available.
