import type { Schemas } from "@/api/client";
import { t } from "@/lib/i18n";

/** Native select styled with the shared .select class; "" is the "none" choice where allowed. */
export function Picker({
  id,
  value,
  onChange,
  options,
  noneLabel,
  testId,
}: {
  id: string;
  value: string;
  onChange: (v: string) => void;
  options: { id: string; label: string }[];
  noneLabel?: string;
  testId?: string;
}) {
  return (
    <select id={id} className="select w-full" value={value} onChange={(e) => onChange(e.target.value)} data-testid={testId}>
      {noneLabel !== undefined && <option value="">{noneLabel}</option>}
      {options.map((o) => (
        <option key={o.id} value={o.id}>
          {o.label}
        </option>
      ))}
    </select>
  );
}

export function templateOptions(templates: Schemas["TemplateSummary"][]) {
  return templates.map((t) => ({ id: t.id, label: `${t.name} (v${t.version})` }));
}

export function topicOptions(topics: Schemas["Topic"][]) {
  return topics.map((t) => ({ id: t.id, label: t.name }));
}

export function templateName(templates: Schemas["TemplateSummary"][], id: string): string {
  return templates.find((t) => t.id === id)?.name ?? id;
}

export function topicName(topics: Schemas["Topic"][], id: string | null | undefined): string {
  if (!id) return t("No topic");
  return topics.find((t) => t.id === id)?.name ?? id;
}
