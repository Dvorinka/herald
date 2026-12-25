import { tText } from "./i18n";

// Status marks: shape carries the class of outcome, the tincture reinforces it,
// the word says it (system.md section 4). Never colour alone.
export type Shape =
  | "ring" | "ring-dashed" | "half" | "ring-dot" | "dot"
  | "triangle" | "square" | "diamond" | "cross" | "slash";
export type Tincture = "argent" | "azure" | "vert" | "or" | "gules" | "purpure" | "sable";

const S = {
  queued: ["ring", "argent", "Queued"],
  scheduled: ["ring-dashed", "argent", "Scheduled"],
  dialing: ["ring", "azure", "Dialing"],
  ringing: ["ring-dashed", "azure", "Ringing"],
  in_progress: ["half", "azure", "In progress"],
  sending: ["half", "azure", "Sending"],
  sent: ["ring-dot", "azure", "Sent"],
  delivered: ["dot", "vert", "Delivered"],
  delayed: ["triangle", "or", "Delayed"],
  busy: ["triangle", "or", "Busy"],
  no_answer: ["ring-dashed", "argent", "No answer"],
  bounced: ["square", "gules", "Bounced"],
  complained: ["diamond", "purpure", "Complained"],
  failed: ["cross", "gules", "Failed"],
  suppressed: ["slash", "argent", "Suppressed"],
  canceled: ["slash", "argent", "Canceled"],
  test: ["diamond", "azure", "Test"],
  received: ["ring-dot", "azure", "Received"],
  duplicate: ["ring-dashed", "argent", "Duplicate"],
  parsed: ["dot", "vert", "Parsed"],
  routed: ["dot", "vert", "Routed"],
  verified: ["dot", "vert", "Verified"],
  pending: ["ring-dashed", "argent", "Pending"],
  expired: ["slash", "argent", "Expired"],
  found: ["dot", "vert", "Found"],
  missing: ["ring-dashed", "argent", "Missing"],
  mismatch: ["cross", "gules", "Mismatch"],
  healthy: ["dot", "vert", "Healthy"],
  degraded: ["triangle", "or", "Degraded"],
  down: ["cross", "gules", "Down"],
  enabled: ["dot", "vert", "Enabled"],
  failing: ["triangle", "or", "Failing"],
  disabled: ["slash", "argent", "Disabled"],
  retrying: ["triangle", "or", "Retrying"],
  ok: ["dot", "vert", "Passed"],
  warn: ["triangle", "or", "Warning"],
  pass: ["dot", "vert", "Pass"],
  fail: ["cross", "gules", "Fail"],
  softfail: ["triangle", "or", "Soft fail"],
  draft: ["ring-dashed", "argent", "Draft"],
  paused: ["triangle", "or", "Paused"],
  completed: ["dot", "vert", "Completed"],
  none: ["ring", "argent", "None"],
  next: ["ring-dashed", "argent", "Next"],
  neutral: ["ring", "argent", ""],
} as const satisfies Record<string, readonly [Shape, Tincture, string]>;

export type StatusKey = keyof typeof S;

const isStatusKey = (k: string): k is StatusKey => Object.hasOwn(S, k);

export interface StatusInfo {
  shape: Shape;
  tincture: Tincture;
  label: string;
}

export function statusOf(key: string): StatusInfo {
  const s = isStatusKey(key) ? S[key] : S.neutral;
  return { shape: s[0], tincture: s[1], label: s[2] ? tText(s[2]) : "" };
}
