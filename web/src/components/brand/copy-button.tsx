import { Check, Copy } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { useEffect, useRef, useState } from "react";

const swap = { type: "spring", duration: 0.3, bounce: 0 } as const;

/** Copy -> check cross-fade (system.md section 9), announced to screen readers. */
export function CopyButton({ value, label = "Copy", className = "" }: { value: string; label?: string; className?: string }) {
  const [done, setDone] = useState(false);
  const t = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(t.current), []);
  return (
    <button
      type="button"
      className={`copy ${className}`}
      aria-label={label}
      data-testid="copy"
      onClick={() => {
        void navigator.clipboard.writeText(value).then(() => {
          setDone(true);
          window.clearTimeout(t.current);
          t.current = window.setTimeout(() => setDone(false), 1400);
        });
      }}
    >
      <AnimatePresence initial={false} mode="popLayout">
        <motion.span
          key={done ? "ok" : "cp"}
          initial={{ opacity: 0, scale: 0.25, filter: "blur(4px)" }}
          animate={{ opacity: 1, scale: 1, filter: "blur(0px)" }}
          exit={{ opacity: 0, scale: 0.25, filter: "blur(4px)" }}
          transition={swap}
          className="grid place-items-center"
        >
          {done ? <Check size={15} className="text-vert" /> : <Copy size={15} />}
        </motion.span>
      </AnimatePresence>
      <span className="sr-only" aria-live="polite">
        {done ? "Copied" : ""}
      </span>
    </button>
  );
}
