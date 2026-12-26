import { useState } from "react";
import { toast } from "sonner";

import { ApiError } from "@/api/client";
import { useChangePassword, useMe, useMySessions, useRevokeOtherSessions, useRevokeSession, useTotpConfirm, useTotpDisable, useTotpEnroll, useTotpRecoveryCodes } from "@/api/queries/auth";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatDateTime } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";

const errText = (err: unknown, fallback: string) => (err instanceof ApiError ? err.message : fallback);

/** Account security for the signed-in user: password, authenticator sign-in and sessions. Opened from the sidebar user row. */
export function SecurityDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {open && <SecurityForm onClose={() => onOpenChange(false)} />}
    </Dialog>
  );
}

function SecurityForm({ onClose }: { onClose: () => void }) {
  useLocale();
  const me = useMe();
  const enroll = useTotpEnroll();
  const confirm = useTotpConfirm();
  const regen = useTotpRecoveryCodes();
  const disable = useTotpDisable();
  const changePassword = useChangePassword();
  const sessions = useMySessions();
  const revokeSession = useRevokeSession();
  const revokeOthers = useRevokeOtherSessions();
  const enabled = me.data?.user.totp_enabled ?? false;

  const [enrollment, setEnrollment] = useState<{ secret: string; otpauth_url: string } | null>(null);
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [confirmCode, setConfirmCode] = useState("");
  const [actionCode, setActionCode] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [passwordError, setPasswordError] = useState<string | null>(null);
  const [passwordDone, setPasswordDone] = useState(false);

  const busy = enroll.isPending || confirm.isPending || regen.isPending || disable.isPending;

  const start = async () => {
    setError(null);
    try {
      setEnrollment(await enroll.mutateAsync());
    } catch (err) {
      setError(errText(err, t("Could not start enrollment.")));
    }
  };

  const enable = async () => {
    setError(null);
    try {
      const res = await confirm.mutateAsync(confirmCode.trim());
      setEnrollment(null);
      setRecoveryCodes(res.recovery_codes);
    } catch (err) {
      setError(errText(err, t("Could not enable authenticator sign-in.")));
    }
  };

  const regenerate = async () => {
    setError(null);
    try {
      const res = await regen.mutateAsync(actionCode.trim());
      setActionCode("");
      setRecoveryCodes(res.recovery_codes);
    } catch (err) {
      setError(errText(err, t("Could not replace the recovery codes.")));
    }
  };

  const turnOff = async () => {
    setError(null);
    try {
      await disable.mutateAsync(actionCode.trim());
      toast.success(t("Authenticator sign-in turned off"));
      onClose();
    } catch (err) {
      setError(errText(err, t("Could not turn off authenticator sign-in.")));
    }
  };

  const submitPassword = async () => {
    setPasswordError(null);
    setPasswordDone(false);
    try {
      await changePassword.mutateAsync({ current_password: currentPassword, new_password: newPassword });
      setCurrentPassword("");
      setNewPassword("");
      setPasswordDone(true);
    } catch (err) {
      setPasswordError(errText(err, t("Could not change your password.")));
    }
  };

  const revokeOne = async (sessionId: string) => {
    try {
      await revokeSession.mutateAsync(sessionId);
      toast.success(t("Session revoked"));
    } catch (err) {
      toast.error(errText(err, t("Could not revoke that session.")));
    }
  };

  const revokeAllOthers = async () => {
    try {
      const res = await revokeOthers.mutateAsync();
      toast.success(tn(res.revoked, "Revoked {count} other session"));
    } catch (err) {
      toast.error(errText(err, t("Could not revoke your other sessions.")));
    }
  };

  const listed = sessions.data?.sessions ?? [];
  const others = listed.filter((s) => !s.current);

  return (
    <DialogContent className="max-h-[85vh] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-lg" data-testid="security-dialog">
      <DialogHeader>
        <DialogTitle>{t("Security")}</DialogTitle>
        <DialogDescription>{t("Your password, authenticator sign-in and signed-in sessions.")}</DialogDescription>
      </DialogHeader>

      {recoveryCodes ? (
        <div className="grid gap-3">
          <p className="text-sm">
            {t("Save these recovery codes somewhere safe. Each one signs you in once, and herald only stores their hashes — they will not be shown again.")}
          </p>
          <ul className="grid gap-1 font-mono text-sm" data-testid="totp-recovery-codes">
            {recoveryCodes.map((code) => (
              <li key={code}>{code}</li>
            ))}
          </ul>
          <DialogFooter>
            <Button variant="primary" onClick={onClose} data-testid="totp-done">{t("Done")}</Button>
          </DialogFooter>
        </div>
      ) : (
        <>
          <div className="grid gap-3">
            <h3 className="text-sm font-semibold">{t("Password")}</h3>
            <div className="grid gap-2">
              <Label htmlFor="pwd-current">{t("Current password")}</Label>
              <Input id="pwd-current" type="password" value={currentPassword} onChange={(e) => setCurrentPassword(e.target.value)} autoComplete="current-password" data-testid="pwd-current" />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="pwd-new">{t("New password")}</Label>
              <Input id="pwd-new" type="password" value={newPassword} onChange={(e) => setNewPassword(e.target.value)} autoComplete="new-password" placeholder={t("12 or more characters")} data-testid="pwd-new" />
            </div>
            {passwordError && <p className="text-sm text-gules-text" role="alert" data-testid="pwd-error">{passwordError}</p>}
            {passwordDone && <p className="text-sm text-fg-muted" data-testid="pwd-done">{t("Password changed. Other sessions were signed out.")}</p>}
            <DialogFooter>
              <Button variant="primary" disabled={changePassword.isPending || currentPassword === "" || newPassword === ""} onClick={() => void submitPassword()} data-testid="pwd-submit">
                {changePassword.isPending ? t("Changing") : t("Change password")}
              </Button>
            </DialogFooter>
          </div>

          <div className="grid gap-3 border-t pt-4">
            <h3 className="text-sm font-semibold">{t("Authenticator sign-in")}</h3>
            <p className="text-sm text-fg-muted">
              {enabled ? t("A six-digit code from your authenticator app (or a recovery code) is required at sign-in.") : t("Add a second factor: sign-in will ask for a code from your authenticator app.")}
            </p>
            {enabled ? (
              <div className="grid gap-4">
                <p className="text-sm text-fg-muted" data-testid="totp-enabled">{t("Authenticator sign-in is on for this account.")}</p>
                <div className="grid gap-2">
                  <Label htmlFor="totp-action-code">{t("Current code")}</Label>
                  <Input id="totp-action-code" value={actionCode} onChange={(e) => setActionCode(e.target.value)} autoComplete="one-time-code" spellCheck={false} placeholder={t("123456 or a recovery code")} data-testid="totp-action-code" />
                </div>
                {error && <p className="text-sm text-gules-text" role="alert" data-testid="totp-error">{error}</p>}
                <DialogFooter>
                  <Button variant="secondary" disabled={busy || actionCode.trim() === ""} onClick={() => void turnOff()} data-testid="totp-disable">{t("Turn off")}</Button>
                  <Button variant="primary" disabled={busy || actionCode.trim() === ""} onClick={() => void regenerate()} data-testid="totp-regen">{t("New recovery codes")}</Button>
                </DialogFooter>
              </div>
            ) : enrollment ? (
              <div className="grid gap-4">
                <p className="text-sm">
                  {t("Add this secret to your authenticator app, or scan its otpauth URL:")}
                </p>
                <p className="font-mono text-sm break-all" data-testid="totp-secret">{enrollment.secret}</p>
                <p className="font-mono text-xs break-all text-fg-muted" data-testid="totp-otpauth">{enrollment.otpauth_url}</p>
                <div className="grid gap-2">
                  <Label htmlFor="totp-confirm-code">{t("Code from the app")}</Label>
                  <Input id="totp-confirm-code" value={confirmCode} onChange={(e) => setConfirmCode(e.target.value)} autoComplete="one-time-code" spellCheck={false} placeholder="123456" data-testid="totp-confirm-code" />
                </div>
                {error && <p className="text-sm text-gules-text" role="alert" data-testid="totp-error">{error}</p>}
                <DialogFooter>
                  <Button variant="primary" disabled={busy || confirmCode.trim() === ""} onClick={() => void enable()} data-testid="totp-confirm-submit">
                    {confirm.isPending ? t("Enabling") : t("Enable authenticator sign-in")}
                  </Button>
                </DialogFooter>
              </div>
            ) : (
              <div className="grid gap-4">
                {error && <p className="text-sm text-gules-text" role="alert" data-testid="totp-error">{error}</p>}
                <DialogFooter>
                  <Button variant="primary" disabled={busy} onClick={() => void start()} data-testid="totp-enroll-start">
                    {enroll.isPending ? t("Starting") : t("Set up authenticator app")}
                  </Button>
                </DialogFooter>
              </div>
            )}
          </div>

          <div className="grid gap-3 border-t pt-4">
            <h3 className="text-sm font-semibold">{t("Sessions")}</h3>
            <p className="text-sm text-fg-muted">{t("Devices signed in to your account. Revoking a session signs it out immediately.")}</p>
            {sessions.isPending ? (
              <p className="text-sm text-fg-muted" data-testid="sessions-loading">{t("Loading sessions…")}</p>
            ) : sessions.isError ? (
              <p className="text-sm text-gules-text" role="alert" data-testid="sessions-error">{t("Could not load your sessions.")}</p>
            ) : (
              <ul className="grid gap-2" data-testid="sessions-list">
                {listed.map((s) => (
                  <li key={s.id} className="flex items-center justify-between gap-3" data-testid="session-row">
                    <div className="grid min-w-0">
                      <span className="text-sm font-medium">{s.current ? t("This device") : t("Signed-in session")}</span>
                      <span className="text-xs text-fg-muted tabular">{t("Signed in {when}", { when: formatDateTime(s.created_at) })}{s.last_seen_at ? t(" · last seen {when}", { when: formatDateTime(s.last_seen_at) }) : ""}</span>
                      {(s.ip_address || s.user_agent) && (
                        <span className="text-xs text-fg-muted tabular truncate" title={[s.ip_address, s.user_agent].filter(Boolean).join(" · ")} data-testid="session-provenance">
                          {s.ip_address ?? t("Unknown address")}{s.user_agent ? ` · ${s.user_agent}` : ""}
                        </span>
                      )}
                    </div>
                    {!s.current && (
                      <Button variant="secondary" disabled={revokeSession.isPending} onClick={() => void revokeOne(s.id)} data-testid="revoke-session">
                        {t("Revoke")}
                      </Button>
                    )}
                  </li>
                ))}
              </ul>
            )}
            {others.length > 0 && (
              <DialogFooter>
                <Button variant="secondary" disabled={revokeOthers.isPending} onClick={() => void revokeAllOthers()} data-testid="revoke-others">
                  {revokeOthers.isPending ? t("Revoking") : t("Revoke other sessions")}
                </Button>
              </DialogFooter>
            )}
          </div>
        </>
      )}
    </DialogContent>
  );
}
