import type { JourneyStep } from "@/components/brand/devices";

/** A milestone that happened. */
export const done = (key: string, label: string, status: string, meta?: string): JourneyStep => ({
  key, label, status, state: "done", ...(meta ? { meta } : {}),
});

/** A milestone still ahead. */
export const pend = (key: string, label: string): JourneyStep => ({
  key, label, status: "pending", state: "pending",
});

/** Where the journey stopped short. */
export const end = (key: string, label: string, status: string, tincture: JourneyStep["tincture"], meta?: string): JourneyStep => ({
  key, label, status, state: "terminal", ...(tincture ? { tincture } : {}), ...(meta ? { meta } : {}),
});
