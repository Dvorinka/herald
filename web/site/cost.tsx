import { useState } from "react";

import {
  COST_DEFAULT_RATE,
  COST_DEFAULT_VOLUME,
  COST_DIRECT_NOTE,
  COST_PRESETS,
  COST_RATE_NOTE,
  COST_SOURCE_NOTE,
  COST_VOLUME_MAX,
  COST_VOLUME_MIN,
  COST_VOLUME_STEP,
  HOSTED_RATES,
  INVICO_EMAIL_RATE_PER_THOUSAND,
  INVICO_MAIL_VOLUMES,
  INVICO_SMS_RATE_PER_MESSAGE,
  INVICO_SMS_VOLUMES,
} from "./content";

// Fixed at module load so the prerender and the browser format identically.
const fmtUsd = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD" });
const fmtRate = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD", minimumFractionDigits: 2, maximumFractionDigits: 4 });
const fmtInt = new Intl.NumberFormat("en-US");

const clampVolume = (v: number) => Math.min(COST_VOLUME_MAX, Math.max(COST_VOLUME_MIN, Math.round(v)));

/**
 * The cost estimator: pick a monthly volume, edit the assumptions, and watch
 * the arithmetic. herald itself is free to self-host; the self-hosted
 * line is the provider's per-1,000 rate (or no per-message fee on direct
 * delivery or your own SMTP), against a clearly labelled hosted-API example
 * from public pricing pages checked 2026-12-09. Every number is an illustration computed
 * from what is on screen, never a quote. Pure state in, markup out: no
 * effects, no measurements, nothing that thrashes layout.
 */
export function Estimator() {
  const [volume, setVolume] = useState(COST_DEFAULT_VOLUME);
  const [mode, setMode] = useState<"provider" | "direct">("provider");
  const [perThousand, setPerThousand] = useState(COST_DEFAULT_RATE);
  const [hostedId, setHostedId] = useState(HOSTED_RATES[0]?.id ?? "");

  const hosted = HOSTED_RATES.find((h) => h.id === hostedId) ?? HOSTED_RATES[0];
  if (!hosted) return null;

  const effective = mode === "direct" ? 0 : perThousand;
  const selfMonthly = (volume / 1000) * effective;
  const hostedMonthly = (volume / 1000) * hosted.rate;
  const diff = Math.round((hostedMonthly - selfMonthly) * 100) / 100;

  const selfFormula =
    mode === "direct"
      ? `${fmtInt.format(volume)} messages, no per-message fee`
      : `${fmtInt.format(volume)} / 1,000 × ${fmtRate.format(effective)} = ${fmtUsd.format(selfMonthly)}`;
  const hostedFormula = `${fmtInt.format(volume)} / 1,000 × ${fmtRate.format(hosted.rate)} = ${fmtUsd.format(hostedMonthly)}`;

  const diffSay =
    diff > 0
      ? `About ${fmtUsd.format(diff)} less per month at these example rates.`
      : diff < 0
        ? `About ${fmtUsd.format(-diff)} more per month at these example rates.`
        : "The same at these example rates.";
  const summary = `At ${fmtInt.format(volume)} messages a month: herald ${mode === "direct" ? "with direct delivery" : "plus your provider"} at ${fmtUsd.format(selfMonthly)}, the ${hosted.name} example at ${fmtUsd.format(hostedMonthly)}. ${diffSay}`;

  const invicoMail = INVICO_MAIL_VOLUMES.map((v) => ({ volume: v, cost: (v / 1000) * INVICO_EMAIL_RATE_PER_THOUSAND }));
  const invicoSms = INVICO_SMS_VOLUMES.map((v) => ({ volume: v, cost: v * INVICO_SMS_RATE_PER_MESSAGE }));

  return (
    <>
    <div className="cost-grid">
      <div className="cost-card cost-assume">
        <div className="cost-field">
          <div className="cost-label-row">
            <label htmlFor="cost-volume">Messages per month</label>
            <input
              id="cost-volume"
              className="cost-num"
              type="number"
              inputMode="numeric"
              min={COST_VOLUME_MIN}
              max={COST_VOLUME_MAX}
              step={COST_VOLUME_STEP}
              value={volume}
              onChange={(e) => {
                const v = e.target.valueAsNumber;
                setVolume(Number.isFinite(v) ? clampVolume(v) : COST_VOLUME_MIN);
              }}
            />
          </div>
          <fieldset className="cost-presets">
            <legend className="sr-only">Volume presets</legend>
            <div className="cost-chips">
              {COST_PRESETS.map((p) => (
                <label key={p} className="cost-chip">
                  <input type="radio" name="cost-preset" value={p} checked={volume === p} onChange={() => setVolume(p)} />
                  <span>{fmtInt.format(p)}</span>
                </label>
              ))}
            </div>
          </fieldset>
          <input
            className="cost-range"
            type="range"
            aria-label="Messages per month, slider"
            min={COST_VOLUME_MIN}
            max={COST_VOLUME_MAX}
            step={COST_VOLUME_STEP}
            value={clampVolume(volume)}
            onChange={(e) => setVolume(clampVolume(e.target.valueAsNumber))}
          />
        </div>

        <fieldset className="cost-field">
          <legend className="cost-legend">How the mail leaves</legend>
          <div className="cost-chips">
            <label className="cost-chip">
              <input type="radio" name="cost-mode" checked={mode === "provider"} onChange={() => setMode("provider")} />
              <span>Through a provider</span>
            </label>
            <label className="cost-chip">
              <input type="radio" name="cost-mode" checked={mode === "direct"} onChange={() => setMode("direct")} />
              <span>Direct or your own SMTP</span>
            </label>
          </div>
        </fieldset>

        <div className="cost-field">
          <div className="cost-label-row">
            <label htmlFor="cost-rate">Provider rate, per 1,000</label>
            <span className="cost-num-wrap">
              <span className="cost-currency" aria-hidden="true">
                $
              </span>
              <input
                id="cost-rate"
                className="cost-num"
                type="number"
                inputMode="decimal"
                min={0}
                step={0.01}
                value={perThousand}
                disabled={mode === "direct"}
                onChange={(e) => {
                  const v = e.target.valueAsNumber;
                  setPerThousand(Number.isFinite(v) ? Math.max(0, v) : 0);
                }}
              />
            </span>
          </div>
          <p className="cost-hint">{mode === "direct" ? COST_DIRECT_NOTE : COST_RATE_NOTE}</p>
        </div>

        <fieldset className="cost-field">
          <legend className="cost-legend">Hosted API example</legend>
          <div className="cost-chips">
            {HOSTED_RATES.map((h) => (
              <label key={h.id} className="cost-chip">
                <input type="radio" name="cost-hosted" value={h.id} checked={hostedId === h.id} onChange={() => setHostedId(h.id)} />
                <span>{h.name}</span>
              </label>
            ))}
          </div>
          <p className="cost-hint">
            {hosted.name}: {hosted.note}, which works out at {fmtRate.format(hosted.rate)} per 1,000.
          </p>
        </fieldset>
      </div>

      <div className="cost-card cost-reckon" aria-label="What the assumptions work out to">
        <div className="cost-line">
          <div className="cost-line-head">
            <span className="cost-who">herald, self-hosted</span>
            <span className="cost-total">{fmtUsd.format(selfMonthly)}</span>
          </div>
          <p className="cost-formula">
            <code>{selfFormula}</code>
          </p>
          <p className="cost-sub">
            The software is free to self-host under FSL-1.1-ALv2. {mode === "direct" ? "Direct delivery adds no per-message fee." : "The only bill is your provider's."}
          </p>
        </div>
        <div className="cost-line">
          <div className="cost-line-head">
            <span className="cost-who">{hosted.name}, hosted example</span>
            <span className="cost-total">{fmtUsd.format(hostedMonthly)}</span>
          </div>
          <p className="cost-formula">
            <code>{hostedFormula}</code>
          </p>
          <p className="cost-sub">An example rate, not a quote: {hosted.note}.</p>
        </div>
        <p className="cost-say" aria-live="polite">
          {summary}
        </p>
        <p className="cost-source">{COST_SOURCE_NOTE}</p>
      </div>
    </div>
    <div className="cost-card invico-costs" data-testid="invico-costs">
      <div className="cost-head">
        <h3>Invico expected costs</h3>
        <p className="cost-hint">
          Reference bills for Invico's own production senders, checked 2026-12-29. Amazon SES charges $0.10 per 1,000 emails; Amazon SNS SMS to Czech numbers costs $0.06609 per sent message. Provider prices change; verify before quoting.
        </p>
      </div>
      <div className="invico-cols">
        <div>
          <h4>Mail via Amazon SES</h4>
          <table className="invico-table">
            <thead><tr><th scope="col">Emails / month</th><th scope="col">Expected cost</th></tr></thead>
            <tbody>
              {invicoMail.map((row) => (
                <tr key={row.volume}><td>{fmtInt.format(row.volume)}</td><td>{fmtUsd.format(row.cost)}</td></tr>
              ))}
            </tbody>
          </table>
        </div>
        <div>
          <h4>SMS via Amazon SNS (CZ)</h4>
          <table className="invico-table">
            <thead><tr><th scope="col">SMS / month</th><th scope="col">Expected cost</th></tr></thead>
            <tbody>
              {invicoSms.map((row) => (
                <tr key={row.volume}><td>{fmtInt.format(row.volume)}</td><td>{fmtUsd.format(row.cost)}</td></tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </div>
    </>
  );
}
