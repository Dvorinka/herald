import { useMemo, useState } from "react";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import {
  useInstanceSettings,
  useSettingsSchema,
  useSyncInstanceSettings,
  useUnsetInstanceSetting,
  useUpdateInstanceSettings,
} from "@/api/queries/settings";
import { ErrorState, Loading, errorText } from "@/components/common";
import { Mark } from "@/components/brand/marks";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { t, tText, useLocale } from "@/lib/i18n";

type Resolved = Schemas["ResolvedSetting"];

function sourceLabel(source: Resolved["source"]): string {
  if (source === "override") return t("App override");
  if (source === "env") return t("Environment");
  return t("Default");
}

function InstanceSettingRow({
  item,
  onSave,
  onPreview,
  onUnset,
  busy,
}: {
  item: Resolved;
  onSave: (key: string, value: string) => Promise<void>;
  onPreview: (key: string, value: string) => Promise<void>;
  onUnset: (key: string) => Promise<void>;
  busy: boolean;
}) {
  useLocale();
  const [draft, setDraft] = useState(item.secret ? "" : item.value);
  const canEdit = !item.bootstrap_only;
  const dirty = item.secret ? draft !== "" : draft !== item.value;

  return (
    <div
      className="flex flex-col gap-3 border-b border-border py-4 last:border-b-0 sm:flex-row sm:items-start sm:justify-between"
      data-testid={`instance-setting-${item.key}`}
    >
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex flex-wrap items-center gap-2">
          <code className="mono text-sm font-medium text-fg">{item.env_var}</code>
          <span className="pill">{sourceLabel(item.source)}</span>
          {item.bootstrap_only && <span className="pill">{t("Bootstrap only")}</span>}
          {item.hot_reloadable && !item.bootstrap_only && <span className="pill">{t("Hot reload")}</span>}
          {item.restart_required && <span className="pill t-or">{t("Restart required")}</span>}
          {item.drifted && <span className="pill t-gules">{t("ENV drifted")}</span>}
        </div>
        <p className="text-xs text-fg-muted">{item.description}</p>
        {item.secret && (
          <p className="text-xs text-fg-muted">
            {t("Secret value:")}{" "}
            <span className="font-medium text-fg">{item.secret_set ? t("Set") : t("Not set")}</span>
          </p>
        )}
      </div>
      {canEdit && (
        <div className="flex w-full shrink-0 flex-wrap items-center gap-2 sm:w-auto">
          {item.type === "enum" && item.enum && item.enum.length > 0 ? (
            <Select
              aria-label={item.env_var}
              className="w-44"
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
            >
              {item.enum.map((opt) => (
                <option key={opt} value={opt}>{opt === "" ? t("(none)") : opt}</option>
              ))}
            </Select>
          ) : item.type === "bool" ? (
            <Select
              aria-label={item.env_var}
              className="w-36"
              value={draft || "false"}
              onChange={(e) => setDraft(e.target.value)}
            >
              <option value="true">{t("True")}</option>
              <option value="false">{t("False")}</option>
            </Select>
          ) : (
            <Input
              aria-label={item.env_var}
              type={item.secret ? "password" : "text"}
              className="w-56"
              placeholder={item.secret ? t("Enter new secret value") : item.default}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
            />
          )}
          <Button variant="secondary" size="sm" disabled={busy || !dirty} onClick={() => void onPreview(item.key, draft)}>
            {t("Preview")}
          </Button>
          <Button size="sm" disabled={busy || !dirty} onClick={() => void onSave(item.key, draft).then(() => { if (item.secret) setDraft(""); })}>
            {t("Save")}
          </Button>
          {item.source === "override" && (
            <Button variant="ghost" size="sm" disabled={busy} onClick={() => void onUnset(item.key)}>
              {t("Reset")}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

export function InstanceSettingsTab() {
  useLocale();
  const schemaQ = useSettingsSchema();
  const instQ = useInstanceSettings();
  const update = useUpdateInstanceSettings();
  const unset = useUnsetInstanceSetting();
  const sync = useSyncInstanceSettings();
  const [group, setGroup] = useState("all");
  const [query, setQuery] = useState("");
  const [preview, setPreview] = useState<Schemas["SettingChange"][] | null>(null);

  const grouped = useMemo(() => {
    const items = instQ.data?.settings ?? [];
    const q = query.trim().toLowerCase();
    return items.filter((item) => {
      if (group !== "all" && item.group !== group) return false;
      if (!q) return true;
      return item.key.toLowerCase().includes(q) || item.env_var.toLowerCase().includes(q) || item.description.toLowerCase().includes(q);
    });
  }, [instQ.data?.settings, group, query]);

  if (schemaQ.isError) return <ErrorState error={schemaQ.error} retry={() => void schemaQ.refetch()} />;
  if (instQ.isError) return <ErrorState error={instQ.error} retry={() => void instQ.refetch()} />;
  if (!schemaQ.data || !instQ.data) return <Loading rows={5} />;

  const { env_sync: envSync, restart_required: restartRequired } = instQ.data;
  const busy = update.isPending || unset.isPending || sync.isPending;

  const handleSave = async (key: string, value: string) => {
    try {
      const res = await update.mutateAsync({ values: { [key]: value }, dry_run: false });
      setPreview(null);
      if (res.env_sync.status === "error") {
        toast.warning(t("Setting saved; ENV sync failed"), { description: res.env_sync.error });
      } else {
        toast.success(t("Instance setting saved"));
      }
    } catch (err) {
      toast.error(t("Not saved"), { description: errorText(err) });
    }
  };

  const handlePreview = async (key: string, value: string) => {
    try {
      const res = await update.mutateAsync({ values: { [key]: value }, dry_run: true });
      setPreview(res.changes);
    } catch (err) {
      toast.error(t("Preview failed"), { description: errorText(err) });
    }
  };

  const handleUnset = async (key: string) => {
    try {
      await unset.mutateAsync(key);
      setPreview(null);
      toast.success(t("Override cleared"));
    } catch (err) {
      toast.error(t("Could not reset setting"), { description: errorText(err) });
    }
  };

  const handleSync = async () => {
    try {
      const res = await sync.mutateAsync();
      if (res.env_sync.status === "error") {
        toast.error(t("ENV sync failed"), { description: res.env_sync.error });
      } else {
        toast.success(t("Managed ENV file synced"));
      }
    } catch (err) {
      toast.error(t("ENV sync failed"), { description: errorText(err) });
    }
  };

  return (
    <div className="stack" data-testid="instance-settings-tab">
      <div className="card flex flex-wrap items-center justify-between gap-4 p-4" data-testid="env-sync-banner">
        <div className="space-y-1">
          <div className="flex items-center gap-2 text-sm font-medium">
            <Mark status={envSync.status === "synced" ? "verified" : envSync.status === "error" ? "failed" : "degraded"} label="" />
            <span>{t("Managed ENV sync:")} {tText(envSync.status)}</span>
            {restartRequired && <span className="pill t-or">{t("Restart required")}</span>}
          </div>
          <p className="text-xs text-fg-muted">
            {envSync.path ? <code className="mono">{envSync.path}</code> : t("Set HERALD_ENV_FILE to enable atomic ENV file writeback.")}
            {envSync.error ? ` - ${envSync.error}` : ""}
          </p>
        </div>
        <Button variant="secondary" size="sm" disabled={busy} onClick={() => void handleSync()} data-testid="sync-env-btn">
          {t("Sync ENV file")}
        </Button>
      </div>

      {preview && preview.length > 0 && (
        <div className="notice t-azure" role="status" data-testid="settings-preview">
          <div className="title">{t("Preview changes")}</div>
          <ul className="mt-1 space-y-1 text-xs">
            {preview.map((c) => (
              <li key={c.key} className="mono">
                {c.env_var}: {c.before || "(empty)"} {"->"} {c.after || "(empty)"}
                {c.restart_required ? ` (${t("Restart required")})` : ""}
              </li>
            ))}
          </ul>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-3">
        <Input
          className="w-64"
          placeholder={t("Filter settings or ENV var")}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          data-testid="instance-settings-filter"
        />
        <Select
          aria-label={t("Setting group")}
          className="w-56"
          value={group}
          onChange={(e) => setGroup(e.target.value)}
        >
          <option value="all">{t("All groups")}</option>
          {schemaQ.data.groups.map((g) => (
            <option key={g.id} value={g.id}>{g.label}</option>
          ))}
        </Select>
      </div>

      <section className="card p-5">
        {grouped.map((item) => (
          <InstanceSettingRow
            key={`${item.key}:${item.source}:${item.value}:${item.secret_set}`}
            item={item}
            busy={busy}
            onSave={handleSave}
            onPreview={handlePreview}
            onUnset={handleUnset}
          />
        ))}
        {grouped.length === 0 && (
          <p className="py-6 text-center text-sm text-fg-muted">{t("No settings match your filter.")}</p>
        )}
      </section>
    </div>
  );
}
