import { useState, type FormEvent } from "react";
import { Link, Navigate, useNavigate, useSearchParams } from "react-router";

import { ApiError } from "@/api/client";
import { useLogin, useMe, useOIDCConfig } from "@/api/queries/auth";
import { AuthShell } from "@/components/auth-shell";
import { Button, buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { authGate, oidcErrorMessage, safeNext, ssoStartPath } from "@/lib/auth";
import { t, useLocale } from "@/lib/i18n";

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

export default function Login() {
  useLocale();
  const me = useMe();
  const login = useLogin();
  const oidc = useOIDCConfig();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const next = params.get("next");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [totpCode, setTotpCode] = useState("");
  const [error, setError] = useState<string | null>(null);

  // Already signed in, or the instance has no users yet: go where the gate says.
  if (me.data) return <Navigate to={safeNext(next)} replace />;
  if (authGate(me.error) === "bootstrap") return <Navigate to={next ? `/bootstrap?next=${encodeURIComponent(next)}` : "/bootstrap"} replace />;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!EMAIL.test(email.trim()) || password === "") {
      setError(t("Enter a valid email and your password."));
      return;
    }
    setError(null);
    try {
      const code = totpCode.trim();
      await login.mutateAsync({ email: email.trim(), password, ...(code ? { totp_code: code } : {}) });
      void navigate(safeNext(next), { replace: true });
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t("Sign-in failed."));
    }
  };

  return (
    <AuthShell title={t("Sign in to herald")} sub={t("Your mail, your instance. Sign in to continue.")}>
      <h1>{t("Sign in")}</h1>
      <p className="lead">{t("Sessions are per person: whoever signs in sees only the projects their role lets them open.")}</p>
      <form className="mt-10 grid max-w-md gap-5" onSubmit={(e) => void submit(e)} noValidate>
        <div className="grid gap-2">
          <Label htmlFor="login-email">{t("Email")}</Label>
          <Input id="login-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" autoComplete="email" spellCheck={false} data-testid="login-email" />
        </div>
        <div className="grid gap-2">
          <Label htmlFor="login-password">{t("Password")}</Label>
          <Input id="login-password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" data-testid="login-password" />
        </div>
        <div className="grid gap-2">
          <Label htmlFor="login-totp">{t("Authenticator or recovery code")}</Label>
          <Input id="login-totp" type="text" value={totpCode} onChange={(e) => setTotpCode(e.target.value)} autoComplete="one-time-code" spellCheck={false} placeholder={t("123456 or a recovery code")} data-testid="login-totp" />
          <p className="text-sm text-fg-muted">{t("Only needed if you turned on authenticator sign-in.")}</p>
        </div>
        {error && <p className="text-sm text-gules-text" role="alert" data-testid="login-error">{error}</p>}
        {!error && oidcErrorMessage(params.get("error")) && <p className="text-sm text-gules-text" role="alert" data-testid="login-error">{oidcErrorMessage(params.get("error"))}</p>}
        <Button type="submit" variant="primary" size="lg" disabled={login.isPending} data-testid="login-submit">
          {login.isPending ? t("Signing in") : t("Sign in")}
        </Button>
      </form>
      {oidc.data?.enabled && (
        <p className="mt-6 max-w-md">
          <a className={buttonVariants({ variant: "secondary", size: "lg" })} href={ssoStartPath(next)} data-testid="login-sso">
            {t("Sign in with SSO")}
          </a>
        </p>
      )}
      <p className="mt-8 text-sm text-fg-muted">
        {t("First time on this instance?")}{" "}
        <Link className="link" to={next ? `/bootstrap?next=${encodeURIComponent(next)}` : "/bootstrap"}>{t("Create the owner account")}</Link>
      </p>
    </AuthShell>
  );
}
