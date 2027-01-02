import { Seg } from "@/components/common";
import { Select } from "@/components/ui/select";
import { setDisplayTimeZone } from "@/lib/format";
import { getLocale, setLocale, t, useLocale, type Locale } from "@/lib/i18n";
import { saveTimezone, useDensity, useTheme, useUIPrefs, type Density, type ThemePref } from "@/lib/theme";
import { useState } from "react";
import { toast } from "sonner";

const COMMON_TIMEZONES = [
  "",
  "UTC",
  "Europe/Prague",
  "Europe/London",
  "Europe/Berlin",
  "Europe/Paris",
  "America/New_York",
  "America/Chicago",
  "America/Denver",
  "America/Los_Angeles",
  "Asia/Tokyo",
  "Asia/Singapore",
  "Australia/Sydney",
];

type RangePref = "24h" | "7d" | "30d" | "90d";

export function AppearanceTab() {
  const locale = useLocale();
  const { resolved, setPref } = useTheme();
  const { density, setDensity } = useDensity();
  const { prefs, update } = useUIPrefs();
  const [tz, setTz] = useState(() => {
    try {
      return localStorage.getItem("herald.timezone") ?? "";
    } catch {
      return "";
    }
  });
  const [themeChoice, setThemeChoice] = useState<ThemePref>(() => {
    try {
      const v = localStorage.getItem("herald.theme");
      if (v === "light" || v === "dark") return v;
    } catch {
      // ignore
    }
    return "system";
  });

  const defaultRange: RangePref = prefs.default_range ?? "7d";

  return (
    <div className="grid max-w-2xl gap-6" data-testid="appearance-settings-tab">
      <section className="card grid gap-4" style={{ padding: "var(--card-pad)" }}>
        <div>
          <h2 className="text-lg font-medium">{t("Theme")}</h2>
          <p className="mt-0.5 text-sm text-fg-muted">{t("Choose light, dark, or match your system preference.")}</p>
        </div>
        <Seg<ThemePref>
          label={t("Theme")}
          value={themeChoice}
          onChange={(next) => {
            setThemeChoice(next);
            setPref(next);
          }}
          options={[
            { value: "system", label: t("System") },
            { value: "light", label: t("Light") },
            { value: "dark", label: t("Dark") },
          ]}
        />
      </section>

      <section className="card grid gap-4" style={{ padding: "var(--card-pad)" }}>
        <div>
          <h2 className="text-lg font-medium">{t("Density")}</h2>
          <p className="mt-0.5 text-sm text-fg-muted">{t("Compact tightens rows, cards, section gaps, table headers, and sidebar items on desktop.")}</p>
        </div>
        <Seg<Density>
          label={t("Density")}
          value={density}
          onChange={(next) => setDensity(next)}
          options={[
            { value: "comfortable", label: t("Comfortable") },
            { value: "compact", label: t("Compact") },
          ]}
        />
      </section>

      <section className="card grid gap-4" style={{ padding: "var(--card-pad)" }}>
        <div>
          <h2 className="text-lg font-medium">{t("Language & time zone")}</h2>
          <p className="mt-0.5 text-sm text-fg-muted">{t("Changes sync to your account preferences across devices.")}</p>
        </div>
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="grid gap-1.5 text-sm">
            <span className="font-medium">{t("Language")}</span>
            <Select
              value={locale}
              onChange={(e) => {
                const next: Locale = e.target.value === "cs" ? "cs" : "en";
                setLocale(next);
              }}
              data-testid="appearance-locale"
            >
              <option value="en">English</option>
              <option value="cs">Čeština</option>
            </Select>
          </label>
          <label className="grid gap-1.5 text-sm">
            <span className="font-medium">{t("Time zone")}</span>
            <Select
              value={tz}
              onChange={(e) => {
                const next = e.target.value;
                setTz(next);
                try {
                  localStorage.setItem("herald.timezone", next);
                } catch {
                  // ignore
                }
                setDisplayTimeZone(next);
                saveTimezone(next);
                toast.success(t("Time zone updated"));
              }}
              data-testid="appearance-timezone"
            >
              {COMMON_TIMEZONES.map((zone) => (
                <option key={zone || "auto"} value={zone}>{zone || t("Browser default")}</option>
              ))}
            </Select>
          </label>
        </div>
        <label className="grid gap-1.5 text-sm sm:max-w-xs">
          <span className="font-medium">{t("Default analytics range")}</span>
          <Select
            value={defaultRange}
            onChange={(e) => {
              const v = e.target.value;
              const next: RangePref = v === "24h" || v === "30d" || v === "90d" ? v : "7d";
              update({ default_range: next });
            }}
            data-testid="appearance-default-range"
          >
            <option value="24h">{t("24 hours")}</option>
            <option value="7d">{t("7 days")}</option>
            <option value="30d">{t("30 days")}</option>
            <option value="90d">{t("90 days")}</option>
          </Select>
        </label>
      </section>

      <section className="card grid gap-2" style={{ padding: "var(--card-pad)" }} data-testid="appearance-preview">
        <div className="flex items-center justify-between gap-2">
          <span className="text-xs font-medium uppercase tracking-wider text-fg-subtle">{t("Live preview")}</span>
          <span className="tag mono">{resolved} · {density} · {getLocale()}</span>
        </div>
        <div className="grid gap-1.5 rounded-lg border border-border bg-bg-sunken p-3 text-sm">
          <div className="flex items-center justify-between" style={{ minHeight: "var(--row)" }}>
            <span className="font-medium">welcome@example.com</span>
            <span className="text-xs text-fg-muted">{t("Delivered")}</span>
          </div>
        </div>
      </section>
    </div>
  );
}
