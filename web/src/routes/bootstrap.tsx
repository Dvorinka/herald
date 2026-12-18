import { Check, Eye, EyeOff } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link, Navigate, useNavigate, useSearchParams } from "react-router";

import { ApiError } from "@/api/client";
import { useBootstrap, useMe } from "@/api/queries";
import { AuthShell } from "@/components/auth-shell";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { authGate, safeNext } from "@/lib/auth";
import { t, useLocale } from "@/lib/i18n";

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
const runes = (s: string) => [...s].length;

export default function Bootstrap() {
  useLocale();
  const me = useMe();
  const bootstrap = useBootstrap();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const next = params.get("next");
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [adminKey, setAdminKey] = useState("");
  const [bootstrapToken, setBootstrapToken] = useState("");
  const [error, setError] = useState<{ message: string; complete: boolean } | null>(null);
  const [showPassword, setShowPassword] = useState(false);
  const [showOptional, setShowOptional] = useState(false);
  const passwordOk = runes(password) >= 12;
  // Step one of the same five-step journey the setup wizard continues.
  const steps = [
    { t: t("Create the owner account") },
    { t: t("Open your project") },
    { t: t("Add a sending domain") },
    { t: t("Publish its DNS records") },
    { t: t("Send a test email") },
  ];

  // Signed in already, or the instance already has users: go where the gate says.
  if (me.data) return <Navigate to={safeNext(next)} replace />;
  if (authGate(me.error) === "login") return <Navigate to={next ? `/login?next=${encodeURIComponent(next)}` : "/login"} replace />;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const trimmed = name.trim();
    if (trimmed === "" || runes(trimmed) > 120) {
      setError({ message: t("Enter a display name of up to 120 characters."), complete: false });
      return;
    }
    if (!EMAIL.test(email.trim())) {
      setError({ message: t("Enter a valid email address."), complete: false });
      return;
    }
    if (runes(password) < 12 || runes(password) > 1024) {
      setError({ message: t("Use a password of at least 12 characters."), complete: false });
      return;
    }
    setError(null);
    try {
      await bootstrap.mutateAsync({
        name: trimmed,
        email: email.trim(),
        password,
        ...(adminKey.trim() ? { adminKey: adminKey.trim() } : {}),
        ...(bootstrapToken.trim() ? { bootstrapToken: bootstrapToken.trim() } : {}),
      });
      void navigate(safeNext(next), { replace: true });
    } catch (err) {
      const apiErr = err instanceof ApiError ? err : null;
      setError({
        message: apiErr ? apiErr.message : t("Account creation failed."),
        complete: apiErr?.code === "bootstrap_complete",
      });
    }
  };

  return (
    <AuthShell title={t("Set up herald")} sub={t("Create the owner account: step one from an empty instance to your first delivered email.")} steps={steps} current={0}>
      <h1>{t("Create the owner account")}</h1>
      <p className="lead">{t("This is the first account on the instance, and its owner. herald stores only an Argon2id hash of the password. Your personal project is created with the account; you can rename it later. Afterwards, set up continues with a domain and a test email.")}</p>
      <form className="mt-10 grid max-w-md gap-5" onSubmit={(e) => void submit(e)} noValidate>
        <div className="grid gap-2">
          <Label htmlFor="bootstrap-name">{t("Your name")}</Label>
          <Input id="bootstrap-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Sam Ortiz" autoComplete="name" spellCheck={false} data-testid="bootstrap-name" />
        </div>
        <div className="grid gap-2">
          <Label htmlFor="bootstrap-email">{t("Email")}</Label>
          <Input id="bootstrap-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" autoComplete="email" spellCheck={false} data-testid="bootstrap-email" />
        </div>
        <div className="grid gap-2">
          <Label htmlFor="bootstrap-password">{t("Password")}</Label>
          <div className="relative">
            <Input id="bootstrap-password" type={showPassword ? "text" : "password"} value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" aria-describedby="bootstrap-password-hint" data-testid="bootstrap-password" className="pr-10" />
            <button
              type="button"
              className="absolute inset-y-0 right-1 flex items-center px-2 text-fg-muted transition-colors hover:text-fg"
              onClick={() => setShowPassword((v) => !v)}
              aria-label={showPassword ? t("Hide password") : t("Show password")}
              aria-pressed={showPassword}
              data-testid="bootstrap-password-toggle"
            >
              {showPassword ? <EyeOff className="size-4" aria-hidden="true" /> : <Eye className="size-4" aria-hidden="true" />}
            </button>
          </div>
          <p id="bootstrap-password-hint" className={`flex items-center gap-1.5 text-sm ${passwordOk ? "text-fg" : "text-fg-muted"}`} aria-live="polite">
            {passwordOk && <Check className="size-3.5" aria-hidden="true" />}
            {passwordOk ? t("Long enough.") : t("At least 12 characters.")}
          </p>
        </div>
        {!showOptional && (
          <p className="text-sm">
            <button type="button" className="link text-fg-muted underline-offset-4 hover:underline" onClick={() => setShowOptional(true)} aria-expanded={false} data-testid="bootstrap-optional-toggle">
              {t("Have an admin API key or a bootstrap token?")}
            </button>
          </p>
        )}
        {showOptional && (
          <>
        <div className="grid gap-2">
          <Label htmlFor="bootstrap-admin-key">{t("Admin API key (optional)")}</Label>
          <Input id="bootstrap-admin-key" type="password" value={adminKey} onChange={(e) => setAdminKey(e.target.value)} autoComplete="off" spellCheck={false} aria-describedby="bootstrap-admin-key-hint" placeholder="hk_…" data-testid="bootstrap-admin-key" />
          <p id="bootstrap-admin-key-hint" className="text-sm text-fg-muted">
            {t("Only when this instance already has a project (for example after ")}<code>herald init</code>{t("): paste a project API key with the legacy admin scope and you become its owner. On a fresh instance, leave this blank.")}
          </p>
        </div>
        <div className="grid gap-2">
          <Label htmlFor="bootstrap-token">{t("Bootstrap token (optional)")}</Label>
          <Input id="bootstrap-token" type="password" value={bootstrapToken} onChange={(e) => setBootstrapToken(e.target.value)} autoComplete="off" spellCheck={false} aria-describedby="bootstrap-token-hint" data-testid="bootstrap-token" />
          <p id="bootstrap-token-hint" className="text-sm text-fg-muted">
            {t("Only when the operator configured a bootstrap token: paste it here. On an instance without one, leave this blank.")}
          </p>
        </div>
          </>
        )}
        {error && <p className="rounded-md border border-gules px-3 py-2 text-sm text-gules-text" role="alert" data-testid="bootstrap-error">{error.message}</p>}
        {error?.complete && (
          <p className="text-sm">
            <Link className="link" to={next ? `/login?next=${encodeURIComponent(next)}` : "/login"}>{t("Sign in instead")}</Link>
          </p>
        )}
        <Button type="submit" variant="primary" size="lg" disabled={bootstrap.isPending} data-testid="bootstrap-submit">
          {bootstrap.isPending ? t("Creating the account") : t("Create the owner account")}
        </Button>
        <p className="text-sm text-fg-muted">{t("Next: open your project, add a domain, send a test email.")}</p>
      </form>
    </AuthShell>
  );
}
