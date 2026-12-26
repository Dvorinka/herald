// Plain-language classification of provider/SMTP failure text. Returns a
// stable reason code so callers can translate the title per locale.

export type FailureReason = "mailbox_missing" | "policy" | "format" | "temporary" | "rejected";

export function smtpFailureReason(text: string | null | undefined): FailureReason | null {
  const s = (text ?? "").toLowerCase();
  if (!s.trim()) return null;
  if (/\b5\.1\.1\b/.test(s) || /user unknown|mailbox.*(not.*exist|unavailable)|no such user|recipient.*not found/.test(s)) {
    return "mailbox_missing";
  }
  if (/\b5\.7\.\d+\b/.test(s) || /not verified|authentication|unauthori[sz]ed|policy|reputation|blacklist|blocked|spam/.test(s)) {
    return "policy";
  }
  if (/\b5\.5\.\d+\b/.test(s) || /syntax|malformed|invalid.*header|message.*too large/.test(s)) {
    return "format";
  }
  if (/\b4\.\d+\.\d+\b/.test(s) || /\b4\d\d\b/.test(s) || /timeout|timed out|try again|temporar|connection refused|unreachable/.test(s)) {
    return "temporary";
  }
  if (/\b5\.\d+\.\d+\b/.test(s) || /\b5\d\d\b/.test(s) || /rejected|refused|denied/.test(s)) {
    return "rejected";
  }
  return null;
}
