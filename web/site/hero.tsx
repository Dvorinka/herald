import { AnimatePresence, motion, useReducedMotion } from "motion/react";
import { useCallback, useEffect, useRef, useState, type CSSProperties } from "react";

import { Call } from "@/components/brand/call";
import { Glyph, Mark } from "@/components/brand/marks";

import { FACTS, FIRST, SCENARIOS, REPO, doc, type Step } from "./content";
import { CallButton, LineButton } from "./devices";

/** Milliseconds between one announcement and the next. */
const GAP = 620;

// SAFETY: CSSProperties has no index for custom properties; --d is read only by the .rise keyframes in site.css.
const after = (ms: number) => ({ "--d": `${ms}ms` }) as CSSProperties;

interface Run {
  steps: readonly Step[];
  shown: number;
  playing: boolean;
}

/**
 * The signature: the call rings out from the mark once, then keeps listening.
 * The console beside it is the product's own logic, playable: pick what
 * happens to an email, send it, and every announcement lands in the ledger
 * with its own wavefront leaving the bell. Nothing is sent; the runs are
 * illustrations, labelled as such.
 */
export function Hero() {
  const glyph = useRef<SVGSVGElement>(null);
  const reduce = useReducedMotion();
  const [mode, setMode] = useState<"proclaim" | "listen">("proclaim");
  const [kick, setKick] = useState(0);
  const [pick, setPick] = useState(FIRST.id);
  // Addresses that bounced or complained. The next send to one never reaches the provider.
  const [suppressed, setSuppressed] = useState<readonly string[]>([]);
  // Starts as a finished run so the prerendered page and a visitor without script see a full ledger.
  const [run, setRun] = useState<Run>({ steps: FIRST.steps, shown: FIRST.steps.length, playing: false });
  const timers = useRef<number[]>([]);
  // The demo that plays on its own once the first call has gone out; a visitor's own choice or send cancels it.
  const demo = useRef<number | undefined>(undefined);

  const play = useCallback((steps: readonly Step[], instant: boolean) => {
    timers.current.forEach((t) => window.clearTimeout(t));
    timers.current = [];
    if (instant) {
      setRun({ steps, shown: steps.length, playing: false });
      return;
    }
    setRun({ steps, shown: 0, playing: true });
    timers.current = steps.map((_, i) =>
      window.setTimeout(() => {
        setRun((r) => ({ ...r, shown: i + 1, playing: i + 1 < steps.length }));
        setKick((k) => k + 1);
      }, 260 + i * GAP),
    );
  }, []);

  useEffect(() => {
    const listen = window.setTimeout(() => setMode("listen"), 1600);
    // Once the first call has gone out, the console demonstrates itself.
    demo.current = reduce ? undefined : window.setTimeout(() => play(FIRST.steps, false), 1900);
    return () => {
      window.clearTimeout(listen);
      window.clearTimeout(demo.current);
      timers.current.forEach((t) => window.clearTimeout(t));
    };
  }, [play, reduce]);

  const scenario = SCENARIOS.find((s) => s.id === pick) ?? FIRST;
  const blocked = scenario.again !== undefined && suppressed.includes(scenario.to);

  const choose = (id: string) => {
    window.clearTimeout(demo.current);
    setPick(id);
    play([], true);
  };
  const send = () => {
    if (run.playing) return;
    window.clearTimeout(demo.current);
    if (scenario.again && !blocked) setSuppressed((s) => [...s, scenario.to]);
    play(blocked && scenario.again ? scenario.again.steps : scenario.steps, Boolean(reduce));
  };

  const rows = run.steps.slice(0, run.shown);
  const last = rows[rows.length - 1];
  const note = blocked && !run.playing && scenario.again ? scenario.again.blurb : scenario.blurb;

  return (
    <section className="hero-l island" id="top" aria-labelledby="hero-title">
      <div className="wrap hero-grid">
        <div className="hero-text">
          <a className="status-pill rise" style={after(0)} href={doc("ROADMAP.md")}>
            <span className="beacon" aria-hidden="true" />
            v1.0 is shipped - send, receive, audiences, SMS and Push, self-hosted
          </a>
          <h1 id="hero-title">
            <span className="h1-line">Email you run yourself.</span> <span className="h1-line dim">Every step announced.</span>
          </h1>
          <p className="lede lift" style={after(180)}>
            herald is open-source email for your app. Send through SES or any SMTP relay, take in mail over HTTPS or on port 25, text and push from the same core, and get a signed webhook every time a message moves.
          </p>
          <div className="ctas rise" style={after(260)}>
            <CallButton href="#run" onInk>
              Run it locally
            </CallButton>
            <LineButton href={REPO} onInk>
              View on GitHub
            </LineButton>
          </div>
        </div>

        <div className="stage">
          <Call bell={glyph} mode={reduce ? "still" : mode} wave={34} spread={0.62} clear={40} kick={kick} />
          <Glyph key={kick} ref={glyph} className={kick > 0 ? "stage-glyph blow" : "stage-glyph"} />
          <section className="console rise" style={after(340)} aria-label="Try an email">
            <div className="console-bar">
              <code>POST /v1/emails</code>
              <span>example run, nothing is sent</span>
            </div>
            <div className="console-to">
              <span>to</span>
              <code>{scenario.to}</code>
            </div>
            <fieldset className="outcomes">
              <legend className="sr-only">What should happen to it</legend>
              {SCENARIOS.map((s) => (
                <label key={s.id} className="outcome">
                  <input type="radio" name="outcome" value={s.id} checked={pick === s.id} onChange={() => choose(s.id)} />
                  <Mark status={s.status} label="" />
                  <span>{s.label}</span>
                </label>
              ))}
            </fieldset>
            <p className="console-note">{note}</p>
            <CallButton onClick={send} busy={run.playing} onInk>
              {run.playing ? "Announcing" : blocked ? "Send it again" : "Send this email"}
            </CallButton>

            <figure className="ledger">
              <figcaption>
                <span>What your app hears</span>
              </figcaption>
              <ol aria-label="Events announced for this email">
                <AnimatePresence initial={false} mode="popLayout">
                  {rows.map((e, i) => (
                    <motion.li
                      key={`${i}-${e.type}`}
                      layout
                      initial={{ opacity: 0, x: -14 }}
                      animate={{ opacity: 1, x: 0 }}
                      exit={{ opacity: 0, transition: { duration: 0.18 } }}
                      transition={{ type: "spring", duration: 0.45, bounce: 0 }}
                    >
                      <Mark status={e.status} label="" />
                      <code>{e.type}</code>
                      <span className="at">{e.at}</span>
                      <span className="what">
                        {scenario.to} · {e.detail}
                      </span>
                    </motion.li>
                  ))}
                </AnimatePresence>
              </ol>
              {rows.length === 0 && <p className="ledger-empty">{run.playing ? "Listening" : "Nothing announced yet. Send the email."}</p>}
            </figure>
            <span className="sr-only" aria-live="polite">
              {!run.playing && kick > 0 && last ? `Announced ${last.type} for ${scenario.to}: ${last.detail}` : ""}
            </span>
          </section>
        </div>
      </div>

      <ul className="wrap glance" aria-label="At a glance">
        {FACTS.map((f) => (
          <li key={f}>{f}</li>
        ))}
      </ul>
    </section>
  );
}
