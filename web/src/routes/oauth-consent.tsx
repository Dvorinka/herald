import { ShieldCheck } from "lucide-react";
import { useState } from "react";
import { Navigate, useLocation, useSearchParams } from "react-router";

import { useMe } from "@/api/queries/auth";
import { useApproveOAuth, useOAuthClient } from "@/api/queries/oauth";
import { ErrorState, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { SwitchButton } from "@/components/ui/switch";
import { authGate } from "@/lib/auth";
import { t, useLocale } from "@/lib/i18n";

export default function OAuthConsent() {
  useLocale();
  const [params] = useSearchParams();
  const location = useLocation();
  const me = useMe();

  const clientId = params.get("client_id") ?? "";
  const redirectURI = params.get("redirect_uri") ?? "";
  const challenge = params.get("code_challenge") ?? "";
  const method = params.get("code_challenge_method") ?? "";
  const state = params.get("state") ?? "";
  const requestedScopes = (params.get("scope") ?? "read")
    .split(/\s+/)
    .map((s) => s.trim())
    .filter(Boolean);

  const client = useOAuthClient(clientId);
  const approve = useApproveOAuth();
  const [selectedProject, setSelectedProject] = useState("");
  const [enabledScopes, setEnabledScopes] = useState<string[]>(requestedScopes);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const gate = authGate(me.error);
  if (gate === "login" || gate === "bootstrap") {
    return <Navigate to={`/${gate}?next=${encodeURIComponent(location.pathname + location.search)}`} replace />;
  }
  if (me.isError) return <div className="mx-auto max-w-lg p-10"><ErrorState error={me.error} retry={() => void me.refetch()} /></div>;
  if (!me.data || client.isLoading) return <div className="p-10"><Loading /></div>;
  if (!clientId || !redirectURI || !challenge || method !== "S256") {
    return (
      <main className="mx-auto max-w-lg p-8">
        <div className="card p-6">
          <h1 className="text-lg font-medium">{t("Invalid authorization request")}</h1>
          <p className="mt-2 text-sm text-fg-muted">{t("This MCP client did not supply valid OAuth 2.1 PKCE parameters.")}</p>
        </div>
      </main>
    );
  }
  if (client.isError || !client.data) {
    return <div className="mx-auto max-w-lg p-10"><ErrorState error={client.error ?? new Error(t("Unknown OAuth client."))} retry={() => void client.refetch()} /></div>;
  }

  const projects = me.data.projects;
  const activeSlug = selectedProject || projects[0]?.slug || "";

  function toggleScope(scope: string) {
    setEnabledScopes((prev) => (prev.includes(scope) ? prev.filter((s) => s !== scope) : [...prev, scope]));
  }

  async function onApprove() {
    setErrorMsg(null);
    if (!activeSlug) {
      setErrorMsg(t("Choose a workspace to authorize."));
      return;
    }
    if (enabledScopes.length === 0) {
      setErrorMsg(t("Select at least one scope."));
      return;
    }
    try {
      const res = await approve.mutateAsync({
        client_id: clientId,
        redirect_uri: redirectURI,
        project_slug: activeSlug,
        scopes: enabledScopes,
        code_challenge: challenge,
        code_challenge_method: "S256",
        ...(state ? { state } : {}),
      });
      window.location.assign(res.redirect_to);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : t("Authorization failed."));
    }
  }

  function onDeny() {
    try {
      const url = new URL(redirectURI);
      url.searchParams.set("error", "access_denied");
      if (state) url.searchParams.set("state", state);
      window.location.assign(url.toString());
    } catch {
      window.history.back();
    }
  }

  return (
    <main className="mx-auto flex min-h-screen max-w-lg items-center p-6" data-testid="oauth-consent-page">
      <div className="card w-full p-6">
        <div className="flex items-center gap-2 text-fg-muted">
          <ShieldCheck size={18} aria-hidden="true" />
          <span className="text-xs font-medium uppercase tracking-wider">{t("Authorize MCP client")}</span>
        </div>
        <h1 className="mt-2 text-xl font-medium">{client.data.client_name}</h1>
        <p className="mt-1 text-sm text-fg-muted">
          {t("This client is requesting access to your Herald workspace via OAuth 2.1 with PKCE.")}
        </p>

        <div className="mt-5 grid gap-4">
          <label className="grid gap-1.5 text-sm">
            <span className="font-medium">{t("Workspace")}</span>
            <Select value={activeSlug} onChange={(e) => setSelectedProject(e.target.value)} data-testid="oauth-workspace-select">
              {projects.map((p) => (
                <option key={p.slug} value={p.slug}>{p.name} ({p.slug})</option>
              ))}
            </Select>
          </label>

          <div className="grid gap-2">
            <span className="text-sm font-medium">{t("Requested scopes")}</span>
            <div className="grid gap-2 rounded-md border border-border p-3">
              {requestedScopes.map((scope) => (
                <div key={scope} className="flex items-center justify-between gap-2">
                  <span className="mono text-xs">{scope}</span>
                  <SwitchButton
                    checked={enabledScopes.includes(scope)}
                    onToggle={() => toggleScope(scope)}
                    label={scope}
                    testId={`oauth-scope-${scope}`}
                  />
                </div>
              ))}
            </div>
          </div>

          <div className="rounded-md border border-border bg-surface-muted p-3 text-xs text-fg-muted">
            {t("Callback URL:")} <span className="mono break-all text-fg">{redirectURI}</span>
          </div>

          {errorMsg && (
            <div className="notice t-gules" role="alert">
              <div className="text">{errorMsg}</div>
            </div>
          )}

          <div className="flex flex-wrap items-center justify-end gap-2 pt-2">
            <Button variant="secondary" onClick={onDeny} disabled={approve.isPending} data-testid="oauth-deny">
              {t("Deny")}
            </Button>
            <Button onClick={() => void onApprove()} disabled={approve.isPending} data-testid="oauth-approve">
              {approve.isPending ? t("Authorizing...") : t("Authorize")}
            </Button>
          </div>
        </div>
      </div>
    </main>
  );
}
