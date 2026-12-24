/** One query-syntax token, e.g. `status:bounced`. The key is also the URL and API param name. */
export interface QueryToken {
  key: string;
  value: string;
}

/** The result of parsing a filter string: recognized tokens plus the free text left over. */
export interface ParsedQuery {
  tokens: QueryToken[];
  text: string;
}

export const EMAIL_QUERY_KEYS = ["status", "to", "from", "domain", "tag", "subject", "provider", "api_key_id", "after", "before", "id"] as const;
export const INBOUND_QUERY_KEYS = ["status", "from", "to", "subject", "after", "before"] as const;

/** Split on whitespace outside double quotes; the quotes themselves are dropped. */
function wordsOf(input: string): string[] {
  const words: string[] = [];
  let current = "";
  let quoted = false;
  for (const ch of input) {
    if (ch === '"') {
      quoted = !quoted;
    } else if (!quoted && /\s/.test(ch)) {
      if (current !== "") {
        words.push(current);
        current = "";
      }
    } else {
      current += ch;
    }
  }
  if (current !== "") words.push(current);
  return words;
}

/**
 * Parse a filter string into recognized `key:value` tokens and the free text
 * left over. Unknown keys and empty values stay free text. One value per key
 * when the tokens become URL params (the last one wins, see tokensToParams).
 */
export function parseQuery(input: string, keys: readonly string[]): ParsedQuery {
  const tokens: QueryToken[] = [];
  const text: string[] = [];
  for (const word of wordsOf(input)) {
    const match = /^([a-z_]+):(.+)$/.exec(word);
    const key = match?.[1];
    const value = match?.[2];
    if (key !== undefined && value !== undefined && value !== "" && keys.includes(key)) {
      tokens.push({ key, value });
    } else {
      text.push(word);
    }
  }
  return { tokens, text: text.join(" ") };
}

export function queryTokenLabel(token: QueryToken): string {
  return /\s/.test(token.value) ? `${token.key}:"${token.value}"` : `${token.key}:${token.value}`;
}

/** Token key becomes the param name. A repeated key keeps its last value. */
export function tokensToParams(tokens: readonly QueryToken[]): URLSearchParams {
  const params = new URLSearchParams();
  for (const token of tokens) params.set(token.key, token.value);
  return params;
}

/** The tokens currently carried by a param set, in key order. */
export function paramsToTokens(params: URLSearchParams, keys: readonly string[]): QueryToken[] {
  const tokens: QueryToken[] = [];
  for (const key of keys) {
    const value = params.get(key);
    if (value) tokens.push({ key, value });
  }
  return tokens;
}
