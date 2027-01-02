import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";

export type StreamStatus = "live" | "reconnecting" | "offline";

/**
 * Opens one EventSource per active workspace and invalidates matching React
 * Query keys on a 500 ms debounce so lists and Overview stay live without
 * hammering the API with polling. Falls back to "reconnecting" / "offline"
 * when EventSource drops so screens know when to enable fallback polling.
 */
export function useEventStreamSync(project: string, enabled = true): StreamStatus {
  const qc = useQueryClient();
  const active = enabled && Boolean(project) && typeof EventSource !== "undefined";
  const [status, setStatus] = useState<StreamStatus>("offline");

  useEffect(() => {
    if (!active) {
      return;
    }
    let timer: ReturnType<typeof setTimeout> | null = null;
    const pending = new Set<string>();
    const flush = () => {
      timer = null;
      const keys = [...pending];
      pending.clear();
      for (const k of keys) {
        void qc.invalidateQueries({ queryKey: [project, k] });
      }
      if (keys.length > 0) {
        void qc.invalidateQueries({ queryKey: [project, "dashboard-bootstrap"] });
      }
    };
    const schedule = (group: string) => {
      pending.add(group);
      if (timer === null) {
        timer = setTimeout(flush, 500);
      }
    };
    const mapEvent = (type: string) => {
      if (type.startsWith("email.")) {
        schedule("emails");
        schedule("stats");
      } else if (type.startsWith("inbound.")) {
        schedule("inbound");
      } else if (type.startsWith("sms.")) {
        schedule("sms-messages");
        schedule("sms-conversations");
        schedule("sms-inbound");
      } else if (type.startsWith("domain.")) {
        schedule("domains");
      } else if (type.startsWith("webhook.")) {
        schedule("webhooks");
      } else if (type.startsWith("voice.")) {
        schedule("voice");
      } else if (type.startsWith("push.")) {
        schedule("push");
      } else if (type.startsWith("settings.")) {
        schedule("posture");
      }
      schedule("events");
    };

    const url = `/v1/events/stream?project=${encodeURIComponent(project)}`;
    const es = new EventSource(url, { withCredentials: true });

    const onOpen = () => setStatus("live");
    const onError = () => {
      setStatus(es.readyState === EventSource.CLOSED ? "offline" : "reconnecting");
    };
    const onMsg = (ev: MessageEvent) => {
      try {
        const parsed: unknown = JSON.parse(String(ev.data));
        if (parsed && typeof parsed === "object" && "type" in parsed && typeof parsed.type === "string") {
          mapEvent(parsed.type);
        }
      } catch {
        schedule("events");
      }
    };

    es.addEventListener("open", onOpen);
    es.addEventListener("error", onError);
    es.addEventListener("message", onMsg);
    for (const prefix of [
      "email.sent", "email.delivered", "email.bounced", "email.failed", "email.queued", "email.test",
      "inbound.received", "inbound.failed",
      "sms.sent", "sms.delivered", "sms.received", "sms.failed",
      "domain.verified", "domain.failed", "webhook.endpoint_disabled",
    ]) {
      es.addEventListener(prefix, onMsg);
    }

    return () => {
      if (timer !== null) clearTimeout(timer);
      es.close();
    };
  }, [project, active, qc]);

  return active ? status : "offline";
}
