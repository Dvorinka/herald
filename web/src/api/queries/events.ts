import { keepPreviousData, useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

import { LIVE } from "./shared";

export function useEvents(subjectId: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "events", subjectId],
    enabled: subjectId !== "",
    queryFn: () =>
      unwrap(api.GET("/v1/events", { params: { header: scoped(p), query: { subject_id: subjectId, limit: 100 } } })),
  });
}

/** The webhook deliveries one event caused, across endpoints (event inspector). */
export function useEventDeliveries(eventId: string) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "event-deliveries", eventId],
    enabled: eventId !== "",
    queryFn: () =>
      unwrap(
        api.GET("/v1/events/{id}/deliveries", {
          params: { header: scoped(p), path: { id: eventId }, query: { limit: 200 } },
        }),
      ),
    refetchInterval: LIVE,
  });
}
export type EventStreamState = "connecting" | "live" | "reconnecting" | "off";

/** Subscribe to GET /v1/events/stream: fetch (not EventSource, which cannot send the Herald-Project header) reads SSE frames, each valid frame goes to `onEvent`, and a dropped stream reconnects with `after` set to the last frame id. The callback is read through a ref, so callers need not memoize it. */
export function useEventStream(type: string, subjectId: string, enabled: boolean, onEvent: (ev: Schemas["Event"]) => void): EventStreamState {
  const p = useProject();
  const [streamState, setStreamState] = useState<EventStreamState>("off");
  const onEventRef = useRef(onEvent);
  useEffect(() => {
    onEventRef.current = onEvent;
  }, [onEvent]);
  useEffect(() => {
    if (!enabled) return;
    let cancelled = false;
    let current: AbortController | null = null;
    let lastId = "";
    let attempt = 0;
    const run = async () => {
      for (;;) {
        if (cancelled) return;
        const ctrl = new AbortController();
        current = ctrl;
        try {
          setStreamState(attempt === 0 ? "connecting" : "reconnecting");
          const qs = new URLSearchParams({
            ...(type ? { type } : {}),
            ...(subjectId ? { subject_id: subjectId } : {}),
            ...(lastId ? { after: lastId } : {}),
          });
          const res = await fetch(`/v1/events/stream?${qs.toString()}`, { headers: scoped(p), credentials: "include", signal: ctrl.signal });
          if (!res.ok || !res.body) throw new Error(`event stream: ${res.status}`);
          attempt = 0;
          setStreamState("live");
          const reader = res.body.getReader();
          const decoder = new TextDecoder();
          let buf = "";
          for (;;) {
            const { done, value } = await reader.read();
            if (done) break;
            buf += decoder.decode(value, { stream: true });
            let cut = buf.indexOf("\n\n");
            while (cut >= 0) {
              const frame = buf.slice(0, cut);
              buf = buf.slice(cut + 2);
              for (const line of frame.split("\n")) {
                if (!line.startsWith("data:")) continue;
                try {
                  // SAFETY: the stream contract puts the event row JSON on the data line; the id is checked to be a string before the row is trusted as a resume cursor.
                  const ev = JSON.parse(line.slice(5).trim()) as Schemas["Event"];
                  if (typeof ev.id === "string") {
                    lastId = ev.id;
                    onEventRef.current(ev);
                  }
                } catch {
                  // A malformed frame must not kill the tail.
                  continue;
                }
              }
              cut = buf.indexOf("\n\n");
            }
          }
          throw new Error("event stream ended");
        } catch {
          if (cancelled) return;
          setStreamState("reconnecting");
          const wait = Math.min(1000 * 2 ** attempt, 15_000);
          attempt += 1;
          await new Promise((r) => setTimeout(r, wait));
        }
      }
    };
    void run();
    return () => {
      cancelled = true;
      current?.abort();
    };
  }, [p, type, subjectId, enabled]);
  return enabled ? streamState : "off";
}

/** The Event log screen: the same event list, optionally one subject (oldest first). While `live` is on it tails the stream instead of polling: each frame invalidates the list so the server applies the same filters. */
export function useEventLog(type: string, subjectId: string, live: boolean, mode?: "live" | "test") {
  const p = useProject();
  const qc = useQueryClient();
  const streamState = useEventStream(
    type,
    subjectId,
    live,
    useCallback(
      () => {
        void qc.invalidateQueries({ queryKey: [p, "event-log", type, subjectId] });
      },
      [p, qc, type, subjectId],
    ),
  );
  const query = useInfiniteQuery({
    queryKey: [p, "event-log", type, subjectId, mode ?? "live"],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/events", {
          params: { header: scoped(p), query: { limit: 50, cursor: pageParam, type: type || undefined, subject_id: subjectId || undefined, mode } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
  });
  return { query, streamState };
}

/** Live arrivals for a list screen: tails the stream for the list's event
 *  family and invalidates its queries per frame. The list's own arrivals
 *  logic holds the new rows behind its bar, and its 15 s poll stays as the
 *  fallback while the stream reconnects (ui.md section 2.10). */
export function useLiveArrivals(kind: "emails" | "inbound"): EventStreamState {
  const p = useProject();
  const qc = useQueryClient();
  const type = kind === "emails" ? "email.*" : "inbound.*";
  return useEventStream(
    type,
    "",
    true,
    useCallback(
      () => {
        void qc.invalidateQueries({ queryKey: [p, kind] });
      },
      [p, qc, kind],
    ),
  );
}

/** Live detail timeline (ui.md section 2.10): tails the stream for one
 *  subject - the server filters by subject_id, the callback rechecks - and
 *  invalidates that subject's detail and timeline queries per frame, so the
 *  journey, notice and timeline move while the page stays open. */
export function useLiveDetail(subjectId: string, kind: "email" | "inbound"): EventStreamState {
  const p = useProject();
  const qc = useQueryClient();
  return useEventStream(
    "",
    subjectId,
    subjectId !== "",
    useCallback(
      (ev: Schemas["Event"]) => {
        if (ev.subject_id !== subjectId) return;
        void qc.invalidateQueries({ queryKey: [p, kind === "email" ? "email" : "inbound-item", subjectId] });
        void qc.invalidateQueries({ queryKey: [p, "events", subjectId] });
      },
      [p, qc, kind, subjectId],
    ),
  );
}
/** One event by id, for deep links (`?sel=`) that fall outside the loaded pages. No retry: an unknown id is a dead link, not a transient failure. */
export function useEvent(id: string, enabled: boolean) {
  const p = useProject();
  return useQuery({
    queryKey: [p, "event", id],
    enabled: enabled && id !== "",
    retry: false,
    queryFn: () =>
      unwrap(api.GET("/v1/events/{id}", { params: { header: scoped(p), path: { id } } })),
    refetchInterval: LIVE,
  });
}
