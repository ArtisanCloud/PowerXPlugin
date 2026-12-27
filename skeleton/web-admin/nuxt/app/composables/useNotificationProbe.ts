import { useApiClient } from "~/composables/api/_client";
import { useRealtimeSubscription } from "./useRealtimeSubscription";

export type NotificationWsState =
  | "idle"
  | "connecting"
  | "connected"
  | "reconnecting"
  | "error";

export interface NotificationProbeEvent {
  id: string;
  topic: string;
  type: string;
  title: string;
  message: string;
  payload: any;
  receivedAt: string;
}

export interface NotificationWsDiag {
  subSent: boolean;
  ackOK: boolean;
  eventOK: boolean;
  welcomeOK: boolean;
  connectedOK: boolean;
  lastAckReqID: string;
  lastEventTopic: string;
  lastEventTraceID: string;
}

const MAX_EVENTS = 50;
function parseIncomingEvent(topic: string, payload: any, defaultTitle: string): NotificationProbeEvent {
  const now = new Date().toISOString();
  const eventType = String(payload?.type || payload?.event_type || "event");
  const title = String(payload?.title || payload?.name || defaultTitle);
  const message = String(payload?.message || payload?.detail || "");
  return {
    id: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
    topic,
    type: eventType,
    title,
    message,
    payload,
    receivedAt: now,
  };
}

// Plugin-local consumers must opt in to a declared topic. A PowerX system
// topic belongs to the host WS endpoint and must never be subscribed through
// the plugin-local /api/ws transport by default.
export function useNotificationProbe(scope = "default", defaultTopic = "") {
  const { t } = useI18n();
  const subscribedTopics = ref<string[]>([]);
  const active = ref(false);

  const statePrefix = `notifications.${scope}`;
  const wsState = useState<NotificationWsState>(`${statePrefix}.ws.state`, () => "idle");
  const wsError = useState<string>(`${statePrefix}.ws.error`, () => "");
  const lastEventAt = useState<string>(`${statePrefix}.lastEventAt`, () => "");
  const lastEventTopic = useState<string>(`${statePrefix}.lastEventTopic`, () => "");
  const unreadCount = useState<number>(`${statePrefix}.unreadCount`, () => 0);
  const events = useState<NotificationProbeEvent[]>(`${statePrefix}.events`, () => []);
  const wsDiag = useState<NotificationWsDiag>(`${statePrefix}.ws.diag`, () => ({
    subSent: false,
    ackOK: false,
    eventOK: false,
    welcomeOK: false,
    connectedOK: false,
    lastAckReqID: "",
    lastEventTopic: "",
    lastEventTraceID: "",
  }));

  const resetDiag = () => {
    wsDiag.value.subSent = false;
    wsDiag.value.ackOK = false;
    wsDiag.value.eventOK = false;
    wsDiag.value.welcomeOK = false;
    wsDiag.value.connectedOK = false;
    wsDiag.value.lastAckReqID = "";
    wsDiag.value.lastEventTopic = "";
    wsDiag.value.lastEventTraceID = "";
  };

  const wsStateLabel = computed(() => t("realtimeProbe." + wsState.value));

  const wsStateColor = computed(() => {
    switch (wsState.value) {
      case "connected":
        return "success";
      case "connecting":
      case "reconnecting":
        return "warning";
      case "error":
        return "error";
      default:
        return "neutral";
    }
  });

  const pushEvent = (event: NotificationProbeEvent) => {
    const next = [event, ...events.value];
    events.value = next.slice(0, MAX_EVENTS);
    unreadCount.value += 1;
    lastEventAt.value = event.receivedAt;
    lastEventTopic.value = event.topic;
    wsDiag.value.eventOK = true;
    wsDiag.value.lastEventTopic = event.topic;
    wsDiag.value.lastEventTraceID = String(
      event?.payload?.trace_id || event?.payload?.traceID || ""
    );
  };

  const subscribeTopic = (topic: string) => {
    const clean = topic.trim();
    if (clean && !subscribedTopics.value.includes(clean)) subscribedTopics.value.push(clean);
  };
  const connect = () => {
    if (active.value) return;
    wsState.value = "connecting";
    wsError.value = "";
    subscribeTopic(defaultTopic);
    active.value = true;
  };
  const disconnect = () => {
    active.value = false;
    wsState.value = "idle";
    resetDiag();
  };

  const markAllRead = () => {
    unreadCount.value = 0;
  };

  const clearEvents = () => {
    events.value = [];
    unreadCount.value = 0;
    lastEventAt.value = "";
    lastEventTopic.value = "";
    wsDiag.value.eventOK = false;
    wsDiag.value.lastEventTopic = "";
    wsDiag.value.lastEventTraceID = "";
  };

  useRealtimeSubscription(() => active.value ? subscribedTopics.value : [], {
    onConnected() {
      wsState.value = "connected";
      wsDiag.value.connectedOK = true;
    },
    onWelcome() { wsDiag.value.welcomeOK = true; },
    onSubscribeSent() { wsDiag.value.subSent = true; },
    onSubscribed(_, id) {
      wsDiag.value.ackOK = true;
      wsDiag.value.lastAckReqID = id || "";
    },
    onEvent(frame) {
      pushEvent(parseIncomingEvent(frame.topic!, frame.payload || {}, t("realtimeProbe.event")));
    },
    onDisconnected() {
      wsState.value = "reconnecting";
      resetDiag();
    },
    onIdentityChanged() {
      disconnect();
      subscribedTopics.value = [];
      clearEvents();
    },
    onError() {
      disconnect();
      wsState.value = "error";
      wsError.value = t("realtimeProbe.error");
    },
  });

  const sendTestNotification = async (
    message?: string,
    options?: { topic?: string; tenantUUID?: string }
  ) => {
    const apiClient = useApiClient();
    const topic = String(options?.topic || "").trim();
    const tenantUUID = String(options?.tenantUUID || "").trim();
    const body = {
      message: String(message || t("realtimeProbe.test")),
      ...(topic ? { topic } : {}),
      ...(tenantUUID ? { tenant_uuid: tenantUUID } : {}),
    };
    const resp: any = await apiClient.post("/admin/notifications/test", body);
    const resolvedTopic = String(resp?.data?.topic || "").trim();
    if (resolvedTopic) {
      subscribeTopic(resolvedTopic);
    }
    return resp;
  };

  return {
    wsState: readonly(wsState),
    wsStateLabel,
    wsStateColor,
    wsError: readonly(wsError),
    wsDiag: readonly(wsDiag),
    lastEventAt: readonly(lastEventAt),
    lastEventTopic: readonly(lastEventTopic),
    unreadCount: readonly(unreadCount),
    events: readonly(events),
    connect,
    disconnect,
    subscribeTopic,
    markAllRead,
    clearEvents,
    sendTestNotification,
  };
}
