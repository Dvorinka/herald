import { animate } from "motion/react";
import { useEffect, useState, useRef } from "react";

import { formatNumber } from "@/lib/format";

/** The headline figure; counts up from 0 when `play` (the proclamation), otherwise static. */
export function CountUp({ value, play, format = formatNumber }: { value: number; play: boolean; format?: (n: number) => string }) {
  const [shown, setShown] = useState(0);
  const from = useRef(0);
  useEffect(() => {
    if (!play) return;
    // Later values (the 15 s refresh) count on from where the figure is, not from 0.
    const a = animate(from.current, value, {
      duration: 0.9,
      ease: [0.2, 0, 0, 1],
      onUpdate: (v) => {
        from.current = v;
        setShown(Math.round(v));
      },
    });
    return () => a.stop();
  }, [value, play]);
  return <>{format(play ? shown : value)}</>;
}
