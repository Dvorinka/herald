import { useState } from "react";
import { toast } from "sonner";

import { ApiError } from "@/api/client";
import { useMe, useTotpConfirm, useTotpDisable, useTotpEnroll, useTotpRecoveryCodes } from "@/api/queries";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

const errText = (err: unknown, fallback: string) => (err instanceof ApiError ? err.message : fallback);

/** Authenticator-app (TOTP) enrollment for the signed-in user, opened from the sidebar user row. */
export function SecurityDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {open && <SecurityForm onClose={() => onOpenChange(false)} />}
    </Dialog>
  );
}

function SecurityForm({ onClose }: { onClose: () => void }) {
  const me = useMe();
  const enroll = useTotpEnroll();
  const confirm = useTotpConfirm();
  const regen = useTotpRecoveryCodes();
  const disable = useTotpDisable();
  const enabled = me.data?.user.totp_enabled ?? false;

  const [enrollment, setEnrollment] = useState<{ secret: string; otpauth_url: string } | null>(null);
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [confirmCode, setConfirmCode] = useState("");
  const [actionCode, setActionCode] = useState("");
  const [error, setError] = useState<string | null>(null);

  const busy = enroll.isPending || confirm.isPending || regen.isPending || disable.isPending;

  const start = async () => {
    setError(null);
    try {
      setEnrollment(await enroll.mutateAsync());
    } catch (err) {
      setError(errText(err, "Could not start enrollment."));
    }
  };

  const enable = async () => {
    setError(null);
    try {
      const res = await confirm.mutateAsync(confirmCode.trim());
      setEnrollment(null);
      setRecoveryCodes(res.recovery_codes);
    } catch (err) {
      setError(errText(err, "Could not enable authenticator sign-in."));
    }
  };

  const regenerate = async () => {
    setError(null);
    try {
      const res = await regen.mutateAsync(actionCode.trim());
      setActionCode("");
      setRecoveryCodes(res.recovery_codes);
    } catch (err) {
      setError(errText(err, "Could not replace the recovery codes."));
    }
  };

  const turnOff = async () => {
    setError(null);
    try {
      await disable.mutateAsync(actionCode.trim());
      toast.success("Authenticator sign-in turned off");
      onClose();
    } catch (err) {
      setError(errText(err, "Could not turn off authenticator sign-in."));
    }
  };

  return (
    <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="security-dialog">
      <DialogHeader>
        <DialogTitle>Authenticator sign-in</DialogTitle>
        <DialogDescription>
          {enabled ? "A six-digit code from your authenticator app (or a recovery code) is required at sign-in." : "Add a second factor: sign-in will ask for a code from your authenticator app."}
        </DialogDescription>
      </DialogHeader>

      {recoveryCodes ? (
        <div className="grid gap-3">
          <p className="text-sm">
            Save these recovery codes somewhere safe. Each one signs you in once, and herald only stores their hashes — they will not be shown again.
          </p>
          <ul className="grid gap-1 font-mono text-sm" data-testid="totp-recovery-codes">
            {recoveryCodes.map((code) => (
              <li key={code}>{code}</li>
            ))}
          </ul>
          <DialogFooter>
            <Button variant="primary" onClick={onClose} data-testid="totp-done">Done</Button>
          </DialogFooter>
        </div>
      ) : enabled ? (
        <div className="grid gap-4">
          <p className="text-sm text-fg-muted" data-testid="totp-enabled">Authenticator sign-in is on for this account.</p>
          <div className="grid gap-2">
            <Label htmlFor="totp-action-code">Current code</Label>
            <Input id="totp-action-code" value={actionCode} onChange={(e) => setActionCode(e.target.value)} autoComplete="one-time-code" spellCheck={false} placeholder="123456 or a recovery code" data-testid="totp-action-code" />
          </div>
          {error && <p className="text-sm text-gules-text" role="alert" data-testid="totp-error">{error}</p>}
          <DialogFooter>
            <Button variant="secondary" disabled={busy || actionCode.trim() === ""} onClick={() => void turnOff()} data-testid="totp-disable">Turn off</Button>
            <Button variant="primary" disabled={busy || actionCode.trim() === ""} onClick={() => void regenerate()} data-testid="totp-regen">New recovery codes</Button>
          </DialogFooter>
        </div>
      ) : enrollment ? (
        <div className="grid gap-4">
          <p className="text-sm">
            Add this secret to your authenticator app, or scan its otpauth URL:
          </p>
          <p className="font-mono text-sm break-all" data-testid="totp-secret">{enrollment.secret}</p>
          <p className="font-mono text-xs break-all text-fg-muted" data-testid="totp-otpauth">{enrollment.otpauth_url}</p>
          <div className="grid gap-2">
            <Label htmlFor="totp-confirm-code">Code from the app</Label>
            <Input id="totp-confirm-code" value={confirmCode} onChange={(e) => setConfirmCode(e.target.value)} autoComplete="one-time-code" spellCheck={false} placeholder="123456" data-testid="totp-confirm-code" />
          </div>
          {error && <p className="text-sm text-gules-text" role="alert" data-testid="totp-error">{error}</p>}
          <DialogFooter>
            <Button variant="primary" disabled={busy || confirmCode.trim() === ""} onClick={() => void enable()} data-testid="totp-confirm-submit">
              {confirm.isPending ? "Enabling" : "Enable authenticator sign-in"}
            </Button>
          </DialogFooter>
        </div>
      ) : (
        <div className="grid gap-4">
          {error && <p className="text-sm text-gules-text" role="alert" data-testid="totp-error">{error}</p>}
          <DialogFooter>
            <Button variant="primary" disabled={busy} onClick={() => void start()} data-testid="totp-enroll-start">
              {enroll.isPending ? "Starting" : "Set up authenticator app"}
            </Button>
          </DialogFooter>
        </div>
      )}
    </DialogContent>
  );
}
