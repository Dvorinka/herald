// Programmable Voice (v1.7): sender CRUD, calls, cancellation, recordings and inbound logs.
export * from "./queries/voice";

// Domain query modules live in ./queries/. This barrel keeps every existing
// "@/api/queries" import working unchanged.
export * from "./queries/auth";
export * from "./queries/stats";
export * from "./queries/emails";
export * from "./queries/inbound";
export * from "./queries/api-keys";
export * from "./queries/domains";
export * from "./queries/providers";
export * from "./queries/templates";
export * from "./queries/suppressions";
export * from "./queries/contacts";
export * from "./queries/webhooks";
export * from "./queries/settings";
export * from "./queries/events";
export * from "./queries/projects";
export * from "./queries/audience";
export * from "./queries/members";
export * from "./queries/organizations";
export * from "./queries/verifications";
