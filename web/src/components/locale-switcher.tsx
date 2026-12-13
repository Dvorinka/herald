import { Check, Globe } from "lucide-react";

import { buttonVariants } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { useTranslation, type Locale } from "@/lib/i18n";

// Language names stay in their own language in both locales, per convention.
const OPTIONS: { value: Locale; label: string }[] = [
  { value: "en", label: "English" },
  { value: "cs", label: "Čeština" },
];

/** Topbar/auth-shell language switcher, next to the theme and density toggles. */
export function LocaleSwitcher() {
  const { t, locale, setLocale } = useTranslation();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        className={`${buttonVariants({ variant: "ghost", size: "sm" })} gap-1.5 px-2`}
        aria-label={t("Switch language")}
        title={t("Switch language")}
        data-testid="locale-switcher"
      >
        <Globe size={16} />
        <span className="text-xs font-medium uppercase">{locale}</span>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-40">
        {OPTIONS.map((o) => (
          <DropdownMenuItem
            key={o.value}
            onClick={() => setLocale(o.value)}
            aria-current={locale === o.value ? "true" : undefined}
            data-testid={`locale-${o.value}`}
          >
            <span className="flex-1">{o.label}</span>
            {locale === o.value && <Check size={16} />}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
