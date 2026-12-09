import { useInView } from "motion/react";
import { useRef, useState, useSyncExternalStore, type ComponentType } from "react";

import { Journey, type JourneyStep } from "@/components/brand/devices";

import { CHAPTERS, type ChapterId } from "./content";
import { Code, Folio, Ladder, Receipt, tabKeys } from "./devices";

const SEND_STEPS: JourneyStep[] = [
  { key: "a", label: "Accepted", meta: "202, em_01M9…", status: "queued", state: "done" },
  { key: "c", label: "Checked", meta: "not suppressed", status: "delivered", state: "done" },
  { key: "q", label: "Queued", meta: "Postgres outbox", status: "queued", state: "done" },
  { key: "s", label: "Sent", meta: "via SES", status: "sent", state: "done" },
  { key: "d", label: "Delivered", meta: "250 2.0.0 OK", status: "delivered", state: "terminal", tincture: "vert" },
];

const noop = () => () => {};

/** Draws itself the first time it is in view. In the prerendered page, and without script, it is simply drawn. */
function SendJourney() {
  const ref = useRef<HTMLDivElement>(null);
  const seen = useInView(ref, { once: true, margin: "0px 0px -10% 0px" });
  const live = useSyncExternalStore(noop, () => true, () => false);
  return <div ref={ref}>{!live ? <Journey steps={SEND_STEPS} play={false} /> : seen ? <Journey steps={SEND_STEPS} play /> : <div className="journey-space" />}</div>;
}

const DEVICES: Record<ChapterId, ComponentType> = {
  send: SendJourney,
  receive: Receipt,
  notify: Ladder,
};

const IDS = CHAPTERS.map((c) => c.id);

/**
 * How it works, one chapter at a time: pick what happens to a message and
 * the stage shows the call you make and the device that follows. All three
 * are in the page for readers without script; the others stay hidden until
 * chosen.
 */
export function Walk() {
  const [cur, setCur] = useState<ChapterId>("send");
  const onKey = tabKeys("walk-tab", IDS, cur, setCur, true);
  return (
    <section className="walk island" id="how" aria-labelledby="how-title">
      <div className="wrap walk-grid">
        <header className="walk-head">
          <Folio n="02">How it works</Folio>
          <h2 id="how-title">Follow one message</h2>
        </header>

        <div className="chapters" role="tablist" aria-orientation="vertical" aria-label="What herald does with a message">
          {CHAPTERS.map((c) => (
            <button
              key={c.id}
              type="button"
              role="tab"
              id={`walk-tab-${c.id}`}
              aria-selected={cur === c.id}
              aria-controls={`walk-panel-${c.id}`}
              tabIndex={cur === c.id ? 0 : -1}
              onClick={() => setCur(c.id)}
              onKeyDown={onKey}
            >
              <span className="n">{c.n}</span>
              <span className="l">{c.label}</span>
              <span className="line">{c.line}</span>
              <span className="c-more">
                <span>{c.body}</span>
              </span>
            </button>
          ))}
        </div>

        <div className="stage-card">
          {CHAPTERS.map((c) => {
            const Device = DEVICES[c.id];
            return (
              <div key={c.id} role="tabpanel" id={`walk-panel-${c.id}`} aria-labelledby={`walk-tab-${c.id}`} hidden={cur !== c.id}>
                <Code label={c.codeLabel}>{c.code}</Code>
                <div className="device">
                  <div className="device-head">{c.deviceHead}</div>
                  <Device />
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </section>
  );
}
