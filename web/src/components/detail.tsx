import type { ReactNode } from "react";
import { Link } from "react-router";

import { CopyButton } from "@/components/brand/copy-button";
import { t, useLocale } from "@/lib/i18n";

/** Where a detail page came from, and which record it is. Goes in the banner's eyebrow. */
export function Crumb({ to, label, id, testId }: { to: string; label: string; id?: string; testId?: string }) {
  useLocale();
  return (
    <div className="crumb">
      <Link to={to} data-testid={testId}>{label}</Link>
      {id && (
        <>
          <span aria-hidden="true">/</span>
          <span className="mono trunc">{id}</span>
          <CopyButton value={id} label={t("Copy id")} />
        </>
      )}
    </div>
  );
}

export interface FactItem {
  k: string;
  v: ReactNode;
  /** The value to copy; also sets the value in mono, because only identifiers are copied. */
  copy?: string;
  title?: string;
}

/** What a record is, at a glance: labelled cells on one plaque. */
export function Plaque({ facts, label, testId }: { facts: FactItem[]; label: string; testId?: string }) {
  useLocale();
  return (
    <dl className="plaque" aria-label={label} data-testid={testId}>
      {facts.map((f) => (
        <div key={f.k}>
          <dt>{f.k}</dt>
          <dd className={f.copy ? "mono" : undefined} title={f.title}>
            <span className="trunc">{f.v}</span>
            {f.copy && <CopyButton value={f.copy} label={t("Copy {name}", { name: f.k })} />}
          </dd>
        </div>
      ))}
    </dl>
  );
}
