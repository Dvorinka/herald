import { Check } from "lucide-react";
import { useRef, useState, type FormEvent, type ReactNode } from "react";
import { Link, useSearchParams } from "react-router";

import { ApiError, type Schemas } from "@/api/client";
import { useMe } from "@/api/queries/auth";
import { useAcceptInvite } from "@/api/queries/members";
import { Call } from "@/components/brand/call";
import { Glyph } from "@/components/brand/marks";
import { ErrorState, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { LocaleSwitcher } from "@/components/locale-switcher";
import { Label } from "@/components/ui/label";
import { t, useLocale } from "@/lib/i18n";

/**
 * The body for POST /v1/invites/accept: a signed-in caller sends the token
 * alone (the server joins their account), anyone else also sends the name
 * and password that create their account.
 */
export function acceptInviteBody(token: string, name: string, password: string, signedIn: boolean): Schemas["AcceptInviteRequest"] {
  return signedIn ? { token } : { token, name: name.trim(), password };
}

/** Full-screen shell for the invite page, the setup wizard's ink rail without the steps. */
function Shell({ title, sub, children }: { title: string; sub: string; children: ReactNode }) {
  useLocale();
  const bell = useRef<SVGSVGElement>(null);
  return (
    <div className="ob" data-testid="invite-accept">
      <aside className="ob-rail" aria-label="herald">
        <div className="ob-call">
          <Call bell={bell} mode="still" wave={26} spread={0.62} clear={20} />
          <Glyph ref={bell} className="glyph" />
        </div>
        <div className="intro">
          <h2>{title}</h2>
          <p>{sub}</p>
        </div>
        <div className="rail-foot"><span>{t("Every step is a public API call.")}</span></div>
      </aside>
      <main className="ob-main">
        <div className="ob-mhead">
          <Glyph className="size-8" />
          <span>{title}</span>
        </div>
        <div className="ob-inner"><div className="mb-4 flex justify-end"><LocaleSwitcher /></div>{children}</div>
      </main>
    </div>
  );
}

export default function InviteAccept() {
  useLocale();
  const me = useMe();
  const accept = useAcceptInvite();
  const [params] = useSearchParams();
  const [token, setToken] = useState(params.get("token") ?? "");
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [joined, setJoined] = useState<Schemas["Me"] | null>(null);

  const signedIn = me.data !== undefined;
  // A 401 from /v1/me (no session, or no users yet on this instance) is the anonymous mode, not a failure.
  const anonymous = me.isError && me.error instanceof ApiError && me.error.status === 401;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (token.trim() === "") {
      setError(t("Paste the invite token from whoever invited you."));
      return;
    }
    if (!signedIn && (name.trim() === "" || password.length < 12)) {
      setError(t("A name and a password of at least 12 characters are required to create your account, or sign in as the invited user first."));
      return;
    }
    setError(null);
    try {
      const body = await accept.mutateAsync(acceptInviteBody(token.trim(), name, password, signedIn));
      setJoined(body);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t("The invite could not be accepted."));
    }
  };

  if (joined) {
    return (
      <Shell title={t("Accept your invite")} sub={t("Your mail, your instance. One account per person, joined to the projects they are invited to.")}>
        <div data-testid="invite-joined">
          <h1 className="flex items-center gap-2"><Check aria-hidden /> {t("You are in")}</h1>
          <p className="lead" data-testid="invite-joined-user">
            {t("{name} ({email}) now has access to:", { name: joined.user.name, email: joined.user.email })}
          </p>
          <ul className="mt-6 grid gap-2">
            {joined.projects.map((p) => (
              <li key={p.id}>
                <Link className="link" to={`/p/${p.slug}/overview`}>{p.name}</Link>{" "}
                <span className="text-fg-muted">({p.role})</span>
              </li>
            ))}
          </ul>
          {joined.projects.length === 0 && <p className="mt-6 text-fg-muted">{t("No projects yet.")}</p>}
        </div>
      </Shell>
    );
  }

  return (
    <Shell title={t("Accept your invite")} sub={t("Your mail, your instance. One account per person, joined to the projects they are invited to.")}>
      <h1>{t("Join the project")}</h1>
      <p className="lead">{t("Someone invited you to a herald project. Paste the token they sent you: without an account it creates yours, signed in as the invited email it joins that account. Tokens expire 7 days after they are sent.")}</p>
      {me.isPending && <div className="mt-10"><Loading /></div>}
      {me.isError && !anonymous && (
        <div className="mt-10"><ErrorState error={me.error} retry={() => void me.refetch()} /></div>
      )}
      {(signedIn || anonymous) && (
        <form className="mt-10 grid max-w-md gap-5" onSubmit={(e) => void submit(e)} noValidate data-testid="invite-form">
          {signedIn && (
            <p className="text-sm text-fg-muted" data-testid="invite-signed-in">
              {t("Signed in as {email}. Accepting joins this account to the project; an invite sent to a different email will be refused.", { email: me.data.user.email })}
            </p>
          )}
          <div className="grid gap-2">
            <Label htmlFor="invite-token">{t("Invite token")}</Label>
            <Input id="invite-token" value={token} onChange={(e) => setToken(e.target.value)} placeholder={t("Paste the token from your invite")} autoComplete="off" spellCheck={false} data-testid="invite-token" />
          </div>
          {anonymous && (
            <>
              <div className="grid gap-2">
                <Label htmlFor="invite-name">{t("Your name")}</Label>
                <Input id="invite-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Sam Ortiz" autoComplete="name" spellCheck={false} data-testid="invite-name" />
              </div>
              <div className="grid gap-2">
                <Label htmlFor="invite-password">{t("Password")}</Label>
                <Input id="invite-password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" data-testid="invite-password" />
                <p className="text-sm text-fg-muted">{t("12 to 1024 characters. This creates your herald account for the invited email and signs you in.")}</p>
              </div>
            </>
          )}
          {error && <p className="text-sm text-gules-text" role="alert" data-testid="invite-error">{error}</p>}
          <Button type="submit" variant="primary" size="lg" disabled={accept.isPending} data-testid="invite-submit">
            {accept.isPending ? t("Accepting") : t("Accept invite")}
          </Button>
        </form>
      )}
    </Shell>
  );
}
