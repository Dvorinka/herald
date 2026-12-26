// Lists poll at 15 s as a fallback; the Emails and Inbound lists also tail
// GET /v1/events/stream (see useLiveArrivals) so new rows surface at once,
// held behind the arrivals bar instead of moving the list.
// The Event log screen tails the same stream instead of polling (see useEventLog).
export const LIVE = 15_000;
export function isAuthError(v: unknown): { code: string; message: string } | undefined {
  if (typeof v !== "object" || v === null || !("error" in v)) return undefined;
  const e = v.error;
  if (typeof e !== "object" || e === null || !("code" in e) || !("message" in e)) return undefined;
  return typeof e.code === "string" && typeof e.message === "string" ? { code: e.code, message: e.message } : undefined;
}
