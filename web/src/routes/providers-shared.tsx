import type { ReactNode } from "react";

import { ApiError } from "@/api/client";
import { Label } from "@/components/ui/label";
import { t } from "@/lib/i18n";

export function errText(err: unknown): string {
  return err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed.");
}

export function Field({ id, label, help, children }: { id: string; label: string; help?: string; children: ReactNode }) {
  return (
    <div className="field">
      <Label htmlFor={id}>{label}</Label>
      {children}
      {help && <p className="field-help">{help}</p>}
    </div>
  );
}

export const selectClass = "h-10 w-full rounded-md border border-border-strong bg-bg px-3 text-md text-fg outline-none focus-visible:border-fg disabled:opacity-50";

export const portOf = (s: string): number | undefined => {
  const n = Number(s);
  return Number.isInteger(n) && n >= 1 && n <= 65535 ? n : undefined;
};

