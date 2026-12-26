/**
 * API key scope vocabulary (v1.0), mirrored from api/openapi.yaml's scope
 * enum and internal/apikey. Legacy bundles (send/read/inbound/admin) keep
 * their original rights; granular <resource>:<action> scopes grant exactly
 * one action on one resource. No wildcards.
 */

export const LEGACY_SCOPES = [
  { value: "send", label: "Send (legacy)", help: "Queue email with POST /v1/emails. Covers emails:send, templates:send and events:send — not sms:send or push:send." },
  { value: "read", label: "Read (legacy)", help: "Every per-resource :read action except sms:read and push:read. Covers mail, events, domains and suppressions." },
  { value: "inbound", label: "Inbound (legacy)", help: "Push raw mail to POST /v1/inbound (inbound:write). Does not read inbound mail." },
  { value: "admin", label: "Admin (legacy)", help: "Passes every scope check, including key management." },
] as const;

export interface ScopeOption {
  value: string;
  label: string;
  help: string;
}

// `help` is a catalogue template: the screen renders it with t() and the
// translated group label as {resource} (see routes/api-keys.tsx).
const read = (resource: string): ScopeOption => ({
  value: `${resource}:read`,
  label: "Read",
  help: "Read {resource}.",
});
const write = (resource: string): ScopeOption => ({
  value: `${resource}:write`,
  label: "Write",
  help: "Create and change {resource}.",
});
const send = (resource: string): ScopeOption => ({
  value: `${resource}:send`,
  label: "Send",
  help: "Send through {resource}.",
});
const admin = (resource: string): ScopeOption => ({
  value: `${resource}:admin`,
  label: "Admin",
  help: "Full control of {resource} (admin-gated before v1.0).",
});

/** Granular scopes grouped by resource, in the spec enum's order. */
export const SCOPE_GROUPS: readonly { resource: string; label: string; scopes: readonly ScopeOption[] }[] = [
  { resource: "emails", label: "Emails", scopes: [read("emails"), send("emails"), admin("emails")] },
  { resource: "domains", label: "Domains", scopes: [read("domains"), write("domains")] },
  { resource: "providers", label: "Providers", scopes: [read("providers"), admin("providers")] },
  { resource: "webhooks", label: "Webhooks", scopes: [read("webhooks"), write("webhooks")] },
  { resource: "inbound", label: "Inbound mail", scopes: [read("inbound"), write("inbound"), admin("inbound")] },
  { resource: "contacts", label: "Contacts & audiences", scopes: [read("contacts"), write("contacts")] },
  { resource: "suppressions", label: "Suppressions", scopes: [read("suppressions"), write("suppressions")] },
  { resource: "templates", label: "Templates", scopes: [read("templates"), write("templates"), send("templates")] },
  { resource: "events", label: "Events", scopes: [read("events"), send("events")] },
  { resource: "triggers", label: "Triggers", scopes: [read("triggers"), write("triggers")] },
  { resource: "broadcasts", label: "Broadcasts", scopes: [read("broadcasts"), write("broadcasts")] },
  { resource: "stats", label: "Stats", scopes: [read("stats")] },
  { resource: "search", label: "Search", scopes: [read("search")] },
  { resource: "dmarc", label: "DMARC reports", scopes: [read("dmarc")] },
  { resource: "tlsrpt", label: "TLS reports", scopes: [read("tlsrpt")] },
  { resource: "instance", label: "Instance", scopes: [read("instance")] },
  { resource: "audit", label: "Audit log", scopes: [admin("audit")] },
  { resource: "settings", label: "Settings", scopes: [admin("settings")] },
  { resource: "projects", label: "Projects", scopes: [admin("projects")] },
  { resource: "members", label: "Members & invites", scopes: [admin("members")] },
  { resource: "apikeys", label: "API keys", scopes: [admin("apikeys")] },
  { resource: "sms", label: "SMS", scopes: [read("sms"), send("sms"), admin("sms")] },
  { resource: "push", label: "Push", scopes: [read("push"), send("push"), write("push")] },
  { resource: "verifications", label: "Verifications", scopes: [read("verifications"), write("verifications")] },
  { resource: "voice", label: "Voice calls", scopes: [read("voice"), send("voice"), admin("voice")] },
];

/** Every valid scope string: legacy bundles, then granular in spec order. */
export const ALL_SCOPES: readonly string[] = [
  ...LEGACY_SCOPES.map((s) => s.value),
  ...SCOPE_GROUPS.flatMap((g) => g.scopes.map((s) => s.value)),
];

export function isKnownScope(value: string): boolean {
  return ALL_SCOPES.includes(value);
}

/** Toggle one scope in a selection, preserving order and avoiding duplicates. */
export function toggleScope<T extends string>(scopes: readonly T[], scope: T): T[] {
  return scopes.includes(scope) ? scopes.filter((s) => s !== scope) : [...scopes, scope];
}

/** Human label for a stored scope; legacy bundles keep their short names. */
export function scopeLabel(scope: string): string {
  const legacy = LEGACY_SCOPES.find((s) => s.value === scope);
  if (legacy) return legacy.value;
  const group = SCOPE_GROUPS.find((g) => g.scopes.some((s) => s.value === scope));
  return group ? `${group.label.toLowerCase()}: ${scope.split(":")[1]}` : scope;
}
