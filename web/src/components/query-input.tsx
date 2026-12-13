import { Search, X } from "lucide-react";
import { useState, type RefObject } from "react";
import { useSearchParams } from "react-router";

import { Kbd } from "@/components/brand/marks";
import { t, useLocale } from "@/lib/i18n";
import { paramsToTokens, parseQuery, queryTokenLabel } from "@/lib/query-syntax";

/**
 * The shared list search (ui.md 1.4): recognized `key:value` tokens become
 * removable chips and URL params; the rest is the free-text `q` param.
 * Remount with `key={q}` when the parent clears filters so the draft resets.
 */
export function QueryInput({
  keys,
  placeholder,
  ariaLabel,
  testId,
  shortcut = false,
  inputRef,
}: {
  keys: readonly string[];
  placeholder: string;
  ariaLabel: string;
  testId: string;
  shortcut?: boolean;
  inputRef?: RefObject<HTMLInputElement | null>;
}) {
  useLocale();
  const [params, setParams] = useSearchParams();
  const q = params.get("q") ?? "";
  const [draft, setDraft] = useState(q);
  const chips = paramsToTokens(params, keys);

  const apply = () => {
    const parsed = parseQuery(draft, keys);
    if (parsed.tokens.length === 0 && parsed.text === q) return;
    const next = new URLSearchParams(params);
    for (const token of parsed.tokens) next.set(token.key, token.value);
    if (parsed.text) next.set("q", parsed.text);
    else next.delete("q");
    setDraft(parsed.text);
    setParams(next, { replace: true });
  };

  const remove = (key: string) => {
    const next = new URLSearchParams(params);
    next.delete(key);
    setParams(next, { replace: true });
  };

  return (
    <>
      <form
        className="input search"
        role="search"
        onSubmit={(e) => {
          e.preventDefault();
          apply();
        }}
      >
        <Search size={18} className="text-fg-subtle" />
        <input
          ref={inputRef}
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onBlur={apply}
          placeholder={placeholder}
          aria-label={ariaLabel}
          className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
          data-testid={testId}
        />
        {shortcut && <Kbd>/</Kbd>}
      </form>
      {chips.length > 0 && (
        <div className="query-chips basis-full" aria-label={t("Active filters")}>
          {chips.map((token) => (
            <span key={token.key} className="query-token" data-testid="query-chip">
              <i>{token.key}</i>:{token.value}
              <button type="button" aria-label={t("Remove filter {label}", { label: queryTokenLabel(token) })} onClick={() => remove(token.key)}>
                <X size={12} />
              </button>
            </span>
          ))}
        </div>
      )}
    </>
  );
}
