import type { ReactNode } from "react";

/**
 * One piece of equipment (a provider, a sender) as a card: what it is, the
 * number or address it speaks from, how it is doing, and what you can do.
 */
export function UnitCard({ testId, icon, kind, name, figure, id, state, children, facts, acts, off = false }: { testId: string; icon: ReactNode; kind: ReactNode; name: string; figure: string; id?: string; state: ReactNode; children?: ReactNode; facts?: { k: string; v: ReactNode; title?: string | undefined }[]; acts: ReactNode; off?: boolean }) {
  return (
    <li className="unit" data-testid={testId} data-off={off || undefined}>
      <div className="unit-top">
        <span className="unit-icon" aria-hidden="true">{icon}</span>
        <div className="two"><span>{name}</span><span className="s">{kind}</span></div>
        <div className="unit-state">{state}</div>
      </div>
      <p className="unit-figure" title={id}>{figure}</p>
      {children}
      {facts && facts.length > 0 && <dl className="unit-facts">{facts.map((f) => <div key={f.k} title={f.title}><dt>{f.k}</dt><dd>{f.v}</dd></div>)}</dl>}
      <div className="unit-acts">{acts}</div>
    </li>
  );
}
