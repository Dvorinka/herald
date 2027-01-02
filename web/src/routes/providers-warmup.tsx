import { DateField } from "@/components/ui/date-time-field";
import { Globe, Pencil, Plus, Server, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useCreateDirectWarmupSchedule, useDeleteDirectWarmupSchedule, useDirectWarmupSchedules, useUpdateDirectWarmupSchedule } from "@/api/queries/providers";
import { CapCells, WarmupRamp } from "@/components/brand/devices";
import { Status } from "@/components/brand/marks";
import { Empty, ErrorState, Loading, Seg } from "@/components/common";
import { UnitCard } from "@/components/unit-card";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { NumberField } from "@/components/ui/number-field";
import { formatNumber } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";

import { errText, Field } from "./providers-shared";

type WarmupSchedule = Schemas["DirectWarmupSchedule"];

export interface WarmupForm {
  scope: "ip" | "domain";
  target: string;
  startDate: string;
  initialCap: string;
  dailyIncrement: string;
  maxCap: string;
  enabled: boolean;
}

const todayUTC = () => new Date().toISOString().slice(0, 10);

export const emptyWarmupForm: WarmupForm = {
  scope: "domain", target: "", startDate: todayUTC(), initialCap: "25", dailyIncrement: "25", maxCap: "500", enabled: true,
};

export function warmupFormFrom(s: WarmupSchedule): WarmupForm {
  return {
    scope: s.scope, target: s.target, startDate: s.start_date,
    initialCap: String(s.initial_cap), dailyIncrement: String(s.daily_increment), maxCap: String(s.max_cap), enabled: s.enabled,
  };
}

const warmupInt = (s: string): number | null => {
  if (!/^\d+$/.test(s.trim())) return null;
  const n = Number(s);
  return Number.isSafeInteger(n) ? n : null;
};

export function warmupFormValid(f: WarmupForm): boolean {
  const initial = warmupInt(f.initialCap);
  const inc = warmupInt(f.dailyIncrement);
  const max = warmupInt(f.maxCap);
  return f.target.trim() !== "" && /^\d{4}-\d{2}-\d{2}$/.test(f.startDate) &&
    initial !== null && inc !== null && max !== null && max >= 1 && max >= initial;
}

export function warmupBody(f: WarmupForm): Schemas["CreateDirectWarmupScheduleRequest"] {
  return {
    scope: f.scope, target: f.target.trim(), start_date: f.startDate,
    initial_cap: warmupInt(f.initialCap) ?? 0, daily_increment: warmupInt(f.dailyIncrement) ?? 0,
    max_cap: warmupInt(f.maxCap) ?? 1, enabled: f.enabled,
  };
}

function WarmupDialog({ schedule, open, onClose }: { schedule: WarmupSchedule | null; open: boolean; onClose: () => void }) {
  useLocale();
  const create = useCreateDirectWarmupSchedule();
  const update = useUpdateDirectWarmupSchedule();
  const editing = schedule !== null;
  const [form, setForm] = useState<WarmupForm>(() => (schedule ? warmupFormFrom(schedule) : emptyWarmupForm));
  const [error, setError] = useState<string | null>(null);
  const set = (patch: Partial<WarmupForm>) => setForm((f) => ({ ...f, ...patch }));
  const pending = create.isPending || update.isPending;
  const canSubmit = !pending && warmupFormValid(form);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!canSubmit) return;
    setError(null);
    try {
      const body = warmupBody(form);
      if (schedule) {
        const saved = await update.mutateAsync({ id: schedule.id, body });
        toast.success(t("Warm-up schedule updated"), { description: `${saved.scope === "ip" ? t("IP") : t("Domain")} ${saved.target}` });
      } else {
        const saved = await create.mutateAsync(body);
        toast.success(t("Warm-up schedule created"), { description: `${saved.scope === "ip" ? t("IP") : t("Domain")} ${saved.target}` });
      }
      onClose();
    } catch (err) {
      setError(errText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="warmup-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{editing ? t("Edit warm-up schedule") : t("Add warm-up schedule")}</DialogTitle>
          <DialogDescription>{t("The daily cap starts at initial_cap on start_date and grows by daily_increment per UTC day up to max_cap.")}</DialogDescription>
        </DialogHeader>
        <form id="warmup-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <span className="field-label">{t("Scope")}</span>
            <Seg label={t("Scope")} value={form.scope} onChange={(scope) => set({ scope })} options={[{ value: "domain", label: t("Domain") }, { value: "ip", label: t("IP") }]} />
          </div>
          <Field id="warmup-target" label={t("Target")} help={form.scope === "ip" ? t("Source IP from HERALD_DIRECT_LOCAL_ADDRS.") : t("Recipient domain, e.g. example.com.")}>
            <Input id="warmup-target" required value={form.target} onChange={(e) => set({ target: e.target.value })} placeholder={form.scope === "ip" ? "203.0.113.5" : "example.com"} data-testid="warmup-target" />
          </Field>
          <Field id="warmup-start-date" label={t("Start date (UTC)")}>
            <DateField id="warmup-start-date" required value={form.startDate} onChange={(e) => set({ startDate: e.target.value })} data-testid="warmup-start-date" />
          </Field>
          <div className="grid grid-cols-3 gap-3">
            <Field id="warmup-initial-cap" label={t("Initial cap")}>
              <NumberField id="warmup-initial-cap" min={0} step={1} required value={form.initialCap} onChange={(e) => set({ initialCap: e.target.value })} data-testid="warmup-initial-cap" />
            </Field>
            <Field id="warmup-daily-increment" label={t("Daily increment")}>
              <NumberField id="warmup-daily-increment" min={0} step={1} required value={form.dailyIncrement} onChange={(e) => set({ dailyIncrement: e.target.value })} data-testid="warmup-daily-increment" />
            </Field>
            <Field id="warmup-max-cap" label={t("Max cap")}>
              <NumberField id="warmup-max-cap" min={1} step={1} required value={form.maxCap} onChange={(e) => set({ maxCap: e.target.value })} data-testid="warmup-max-cap" />
            </Field>
          </div>
          <div className="flex items-center gap-2 text-md">
            <Checkbox id="warmup-enabled" checked={form.enabled} onCheckedChange={(v) => set({ enabled: v })} data-testid="warmup-enabled" />
            <label htmlFor="warmup-enabled" className="cursor-pointer">{t("Enabled")}</label>
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button type="submit" form="warmup-form" disabled={!canSubmit} data-testid={editing ? "save-warmup-submit" : "create-warmup-submit"}>
            {pending ? t("Saving") : editing ? t("Save changes") : t("Create schedule")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DeleteWarmupDialog({ schedule, onClose }: { schedule: WarmupSchedule | null; onClose: () => void }) {
  useLocale();
  const del = useDeleteDirectWarmupSchedule();
  const [error, setError] = useState<string | null>(null);
  const submit = async () => {
    if (!schedule) return;
    setError(null);
    try {
      await del.mutateAsync(schedule.id);
      toast.success(t("Warm-up schedule deleted"), { description: schedule.target });
      onClose();
    } catch (err) {
      setError(errText(err));
    }
  };
  return (
    <Dialog open={schedule !== null} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-warmup-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Delete {target}?", { target: schedule?.target ?? "" })}</DialogTitle>
          <DialogDescription>{t("Deleting this warm-up schedule removes its daily counters and uncaps direct delivery for this target.")}</DialogDescription>
        </DialogHeader>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={del.isPending} data-testid="confirm-delete-warmup">
            {del.isPending ? t("Deleting") : t("Delete schedule")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function DirectWarmupSection() {
  useLocale();
  const schedules = useDirectWarmupSchedules();
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<WarmupSchedule | null>(null);
  const [deleting, setDeleting] = useState<WarmupSchedule | null>(null);
  if (schedules.isError) return <ErrorState error={schedules.error} retry={() => void schedules.refetch()} />;
  if (!schedules.data) return <Loading rows={2} />;
  const list = schedules.data.data;
  return (
    <section className="section" aria-labelledby="warmup-heading" data-testid="warmup-section">
      <div className="section-head">
        <h2 id="warmup-heading">{t("Direct delivery warm-up")}</h2>
        <span className="meta">{t("{count} schedules", { count: formatNumber(list.length) })}</span>
        <Button variant="secondary" size="sm" onClick={() => setCreating(true)} data-testid="open-create-warmup"><Plus />{t("Add warm-up schedule")}</Button>
      </div>
      <p className="sub mb-4">{t("Daily send caps ramping per UTC day for direct delivery: one schedule per source IP or recipient domain. Messages over the cap wait queued for the next UTC day.")}</p>
      {list.length === 0 ? (
        <Empty title={t("No warm-up schedules yet")}>
          {t("Direct delivery is uncapped unless a schedule limits a source IP or recipient domain.")}
        </Empty>
      ) : (
        <ul className="units" aria-label={t("Direct delivery warm-up")} data-testid="warmup-table">
          {list.map((w) => {
            const left = w.daily_increment > 0 && w.today_cap < w.max_cap ? Math.ceil((w.max_cap - w.today_cap) / w.daily_increment) : 0;
            return (
              <UnitCard
                key={w.id}
                testId="warmup-row"
                icon={w.scope === "ip" ? <Server /> : <Globe />}
                name={w.target}
                kind={w.scope === "ip" ? t("IP") : t("Domain")}
                figure={`${w.initial_cap} -> ${w.max_cap} (+${w.daily_increment}/${t("day")})`}
                off={!w.enabled}
                state={<Status status={w.enabled ? "ok" : "disabled"}>{w.enabled ? t("Enabled") : t("Paused")}</Status>}
                facts={[
                  { k: t("Starts"), v: w.start_date },
                  { k: t("Full ramp"), v: w.today_cap >= w.max_cap ? t("At max cap") : left > 0 ? tn(left, "{count} day") : t("Paused") },
                ]}
                acts={
                  <span className="acts">
                    <Button variant="ghost" size="icon-sm" aria-label={t("Edit")} title={t("Edit")} onClick={() => setEditing(w)} data-testid={`edit-warmup-${w.id}`}><Pencil /></Button>
                    <Button variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} title={t("Delete")} onClick={() => setDeleting(w)} data-testid={`delete-warmup-${w.id}`}><Trash2 /></Button>
                  </span>
                }
              >
                <div className="unit-meter">
                  <WarmupRamp initial={w.initial_cap} max={w.max_cap} todayCap={w.today_cap} todayUsed={w.today_used} />
                  <CapCells used={w.today_used} cap={w.today_cap} n={24} />
                  <span>{t("{used} of {cap} today", { used: formatNumber(w.today_used), cap: formatNumber(w.today_cap) })}</span>
                </div>
              </UnitCard>
            );
          })}
        </ul>
      )}
      {creating && <WarmupDialog key="new" schedule={null} open onClose={() => setCreating(false)} />}
      {editing && <WarmupDialog key={editing.id} schedule={editing} open onClose={() => setEditing(null)} />}
      <DeleteWarmupDialog schedule={deleting} onClose={() => setDeleting(null)} />
    </section>
  );
}

