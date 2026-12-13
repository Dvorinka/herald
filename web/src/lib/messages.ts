// The dashboard message catalogue (English + Czech).
//
// Convention: the English source string is the key (gettext-style), so a
// call site reads `t("Sign in")` and the catalogue is the single place a
// translation can be missing. `en` maps every key to itself, except plural
// bases which carry one entry per CLDR category the two locales need:
// `"<base>#one"`, `"<base>#few"` and `"<base>#other"` (English has no
// distinct "few" form, so its #few entry repeats #other; Czech uses all
// three, via Intl.PluralRules). Placeholders look like `{name}`.
//
// `cs` must have exactly the same keys as `en`; i18n.test.ts enforces it.

export const en = {
  "Language": "Language",
  "English": "English",
  "Čeština": "Čeština",
  "Switch language": "Switch language",
  "Switch to English": "Switch to English",
  "Switch to Čeština": "Switch to Čeština",
  "just now": "just now",
  "{value} ago": "{value} ago",
  "in {value}": "in {value}",
  "Removed": "Removed",
  "{count} day#one": "{count} day",
  "{count} day#few": "{count} days",
  "{count} day#other": "{count} days",
} as const;

export type MessageKey = keyof typeof en;

/** Base of a plural message: the part before `#one` in a plural key. */
export type PluralBaseKey = MessageKey extends infer K ? (K extends `${infer B}#one` ? B : never) : never;

export const cs: Record<MessageKey, string> = {
  "Language": "Jazyk",
  "English": "English",
  "Čeština": "Čeština",
  "Switch language": "Změnit jazyk",
  "Switch to English": "Přepnout na English",
  "Switch to Čeština": "Přepnout na Čeština",
  "just now": "právě teď",
  "{value} ago": "před {value}",
  "in {value}": "za {value}",
  "Removed": "Odebráno",
  "{count} day#one": "{count} den",
  "{count} day#few": "{count} dny",
  "{count} day#other": "{count} dnů",
};
