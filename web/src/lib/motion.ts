import { useReducedMotion } from "motion/react";
import { useState } from "react";

export const springUi = { type: "spring", duration: 0.3, bounce: 0 } as const;
export const springLayout = { type: "spring", duration: 0.4, bounce: 0 } as const;

const seen = new Set<string>();

/**
 * True the first time a moment plays in this browser session (system.md
 * section 9: the proclamation plays on the first overview of a session).
 * Always false under reduced motion.
 */
export function useFirstTime(moment: string): boolean {
  const reduce = useReducedMotion();
  const [first] = useState(() => {
    if (reduce || seen.has(moment)) return false;
    seen.add(moment);
    try {
      const key = `herald.played.${moment}`;
      if (sessionStorage.getItem(key)) return false;
      sessionStorage.setItem(key, "1");
    } catch {
      // storage blocked: the in-memory set still limits it to once per load
    }
    return true;
  });
  return first;
}
