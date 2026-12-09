import { AnimatePresence, motion, useReducedMotion } from "motion/react";
import { useEffect, useRef, useState } from "react";

import { Call } from "@/components/brand/call";
import { Glyph, Mark } from "@/components/brand/marks";

import { HEARD, doc } from "./content";
import { CallButton, LineButton } from "./devices";

const SHOWN = 5;

/**
 * The signature: the call rings out from the mark once, then keeps listening.
 * Every wavefront that leaves the bell delivers one announcement to the
 * ledger, so the dither and the feed run on the same clock.
 */
export function Hero() {
  const glyph = useRef<SVGSVGElement>(null);
  const reduce = useReducedMotion();
  const [mode, setMode] = useState<"proclaim" | "listen">("proclaim");
  const [count, setCount] = useState(SHOWN);
  const [kick, setKick] = useState(0);
  // Pressing the trumpet announces the next event now, with a rush of sound.
  const sound = () => {
    setKick((k) => k + 1);
    setCount((c) => c + 1);
  };
  const latest = HEARD[(count - 1) % HEARD.length];

  useEffect(() => {
    const t = window.setTimeout(() => setMode("listen"), 1600);
    return () => window.clearTimeout(t);
  }, []);

  const rows = Array.from({ length: Math.min(count, SHOWN) }, (_, i) => count - 1 - i);

  return (
    <section className="hero-l on-ink" id="top" aria-labelledby="hero-title">
      <Call bell={glyph} mode={reduce ? "still" : mode} wave={34} spread={0.62} clear={40} kick={kick} onWave={() => setCount((c) => c + 1)} />
      <div className="wrap hero-grid">
        <div className="hero-copy">
          <a className="status-pill" href={doc("ROADMAP.md")}>
            <span className="beacon" aria-hidden="true" />
            Pre-alpha: v0.1 is being built in the open
          </a>
          <h1 id="hero-title">Every step of your mail, announced.</h1>
          <p className="lede">
            herald is an open-source email platform you run yourself. It sends through SES or any SMTP relay, takes in raw mail over
            HTTPS or on its own port 25, and tells your app with a signed webhook every time a message moves.
          </p>
          <div className="ctas">
            <CallButton href="#run" onInk>
              Run it locally
            </CallButton>
            <LineButton href="https://github.com/Dvorinka/herald" onInk>
              View on GitHub
            </LineButton>
          </div>
        </div>

        <div className="stage">
          <button type="button" className="horn" onClick={sound}>
            <Glyph ref={glyph} className="stage-glyph" />
            <span className="horn-label">Sound the call</span>
          </button>
          <span className="sr-only" aria-live="polite">
            {kick > 0 && latest ? `Announced ${latest.type} for ${latest.subject}` : ""}
          </span>
          <figure className="ledger">
            <figcaption>
              <span>What your app hears</span>
              <span className="ledger-note">example events</span>
            </figcaption>
            <ol aria-hidden="true">
              <AnimatePresence initial={false} mode="popLayout">
                {rows.map((n) => {
                  const e = HEARD[n % HEARD.length];
                  if (!e) return null;
                  return (
                    <motion.li
                      key={n}
                      layout
                      initial={{ opacity: 0, x: -14 }}
                      animate={{ opacity: 1, x: 0 }}
                      exit={{ opacity: 0, transition: { duration: 0.18 } }}
                      transition={{ type: "spring", duration: 0.45, bounce: 0 }}
                    >
                      <Mark status={e.status} label="" />
                      <code>{e.type}</code>
                      <span className="who">{e.subject}</span>
                      <span className="what">{e.detail}</span>
                    </motion.li>
                  );
                })}
              </AnimatePresence>
            </ol>
          </figure>
        </div>
      </div>
    </section>
  );
}
