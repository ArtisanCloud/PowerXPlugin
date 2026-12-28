import { normalizeBearerToken } from "./host-session";
import { createGrantCoordinator, delay } from "./ws-coordinator";
import { resolvePluginApiBase, type PluginWsOptions } from "./ws";
import type { PowerXApiFetchClient } from "./api-fetch";

export interface RealtimeGrantOptions {
  apiClient?: Pick<PowerXApiFetchClient, "post">;
  debounceMs?: number;
  minGrantIntervalMs?: number;
  maxGrantRetries?: number;
  retryBaseMs?: number;
  maxRetryDelayMs?: number;
}

const path = "/admin/runtime/ws-bus/grant";
export function statusOf(error: any): number {
  return Number(error?.response?.status ?? error?.statusCode ?? error?.status ?? 0);
}

function retryAfter(value: string | null) {
  if (!value) return 0;
  if (/^\d+$/.test(value)) return Number(value) * 1000;
  return Math.max(0, Date.parse(value) - Date.now()) || 0;
}

export function createGrantRequest(options: PluginWsOptions & RealtimeGrantOptions) {
  const { pluginId, tenantUuid, memberUuid, token, insidePowerX, apiClient } = options;
  // Validate before even an injected client can send a grant to a Core route.
  const base = insidePowerX ? resolvePluginApiBase(options, true).href : options.apiBaseURL || "/api/v1";
  const gate = createGrantCoordinator([pluginId, tenantUuid!, memberUuid!], options.minGrantIntervalMs ?? 300);
  const send = async (topics: string[], signal: AbortSignal) => {
    const body = { topics, tenant_uuid: tenantUuid };
    if (apiClient) return apiClient.post<any>(path, body, { signal, tenantUuid, retry: 0 });
    const response = await fetch(base.replace(/\/+$/, "") + path, {
      method: "POST", body: JSON.stringify(body), signal,
      headers: { "Content-Type": "application/json", tenant_uuid: tenantUuid!, ...(token ? { Authorization: normalizeBearerToken(token) } : {}) },
    });
    if (!response.ok) {
      const data = await response.json().catch(() => null);
      throw Object.assign(new Error("WS_GRANT_FAILED"), { response, data });
    }
    return response.json();
  };
  return async (topics: string[], signal: AbortSignal) => {
    for (let attempt = 0; ; attempt++) {
      await gate.acquire(signal);
      signal.throwIfAborted();
      let envelope;
      try {
        envelope = await send(topics, signal);
      } catch (error: any) {
        signal.throwIfAborted();
        const status = statusOf(error);
        if (status !== 429 && (status || error instanceof SyntaxError)) throw error;
        const backoff = (options.retryBaseMs ?? 500) * 2 ** attempt;
        const wait = Math.max(backoff, retryAfter(error?.response?.headers?.get?.("Retry-After")));
        if (status === 429) await gate.defer(Date.now() + wait, signal);
        if (attempt >= (options.maxGrantRetries ?? 3) || wait > (options.maxRetryDelayMs ?? 30_000)) throw error;
        await delay(wait, signal);
        continue;
      }
      const grant = envelope?.data;
      if (grant?.ok === false || !Array.isArray(grant?.topics) || !topics.every(t => grant.topics.includes(t))) {
        throw new Error("WS_GRANT_INCOMPLETE");
      }
      // Local Skeleton has no expiring grant. It is valid only for this live subscription.
      if (!insidePowerX && grant.ok === true && grant.expires_at == null) return Infinity;
      const expires = Date.parse(grant.expires_at);
      if (!(expires > Date.now())) throw new Error("WS_GRANT_EXPIRY_INVALID");
      return expires;
    }
  };
}
