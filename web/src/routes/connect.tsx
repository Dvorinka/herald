import { Link } from "react-router";
import { ArrowUpRight, KeyRound, Plus, Send } from "lucide-react";
import { useMemo, useState } from "react";

import { useApiKeys } from "@/api/queries/api-keys";
import { useMe } from "@/api/queries/auth";
import { useOAuthGrants, useRevokeOAuthGrant } from "@/api/queries/oauth";
import { CopyButton } from "@/components/brand/copy-button";
import { Status } from "@/components/brand/marks";
import { Empty, ErrorState, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Button } from "@/components/ui/button";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

import { CreateKeyDialog } from "./api-keys";

type ClientKey = "claude" | "codex" | "cursor" | "opencode" | "vscode";
type ConnectScope = "project" | "account";

interface ClientOption {
  value: ClientKey;
  label: string;
  projectFile: string;
  accountFile: string;
  install: string;
}

const FALLBACK_CLIENT: ClientOption = {
  value: "claude",
  label: "Claude Code",
  projectFile: ".mcp.json",
  accountFile: "~/.claude.json",
  install: "claude",
};

const CLIENTS: ClientOption[] = [
  FALLBACK_CLIENT,
  { value: "codex", label: "Codex", projectFile: ".codex/config.toml", accountFile: "~/.codex/config.toml", install: "codex" },
  { value: "cursor", label: "Cursor", projectFile: ".cursor/mcp.json", accountFile: "~/.cursor/mcp.json", install: "cursor" },
  { value: "opencode", label: "OpenCode", projectFile: "opencode.json", accountFile: "~/.config/opencode/opencode.json", install: "opencode" },
  { value: "vscode", label: "VS Code", projectFile: ".vscode/mcp.json", accountFile: "~/.config/Code/User/mcp.json", install: "vscode" },
];

/** Clean-room monochrome geometric marks for supported MCP coding clients. */
function ClientMark({ client }: { client: ClientKey }) {
  switch (client) {
    case "claude":
      return (
        <svg viewBox="0 0 24 24" width={18} height={18} fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" aria-hidden="true" className="shrink-0">
          <path d="M12 3v18M3 12h18M5.6 5.6l12.8 12.8M18.4 5.6L5.6 18.4" />
        </svg>
      );
    case "codex":
      return (
        <svg viewBox="0 0 24 24" width={18} height={18} fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" className="shrink-0">
          <path d="M12 2.5l8 4.6v9.8l-8 4.6-8-4.6V7.1z" />
          <path d="M9.8 9.5L7.5 12l2.3 2.5M14.2 9.5L16.5 12l-2.3 2.5" />
        </svg>
      );
    case "cursor":
      return (
        <svg viewBox="0 0 24 24" width={18} height={18} fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinejoin="round" aria-hidden="true" className="shrink-0">
          <path d="M12 2.5l8.5 5v9L12 21.5 3.5 16.5v-9z" />
          <path d="M12 2.5L20.5 7.5 12 12.5 3.5 7.5z" fill="currentColor" fillOpacity="0.18" />
          <path d="M12 12.5v9" />
        </svg>
      );
    case "opencode":
      return (
        <svg viewBox="0 0 24 24" width={18} height={18} fill="none" stroke="currentColor" strokeWidth={1.9} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" className="shrink-0">
          <rect x="3" y="4" width="18" height="16" rx="3" />
          <path d="M7.5 9.5L10.5 12l-3 2.5M12.5 14.5h4" />
        </svg>
      );
    case "vscode":
      return (
        <svg viewBox="0 0 24 24" width={18} height={18} fill="none" stroke="currentColor" strokeWidth={1.9} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" className="shrink-0">
          <path d="M17.5 3.5L20.5 5v14l-3 1.5L4 9.5l2.2-1.8 11.3 8.8V3.5z" />
          <path d="M17.5 3.5L4 14.5l2.2 1.8L17.5 7.5" />
        </svg>
      );
  }
}

function snippetFor(client: ClientKey, env: Record<string, string>): string {
  const base = { command: "herald", args: ["mcp", "serve"], env };
  switch (client) {
    case "claude":
    case "cursor":
      return JSON.stringify({ mcpServers: { herald: base } }, null, 2);
    case "vscode":
      return JSON.stringify({ servers: { herald: { type: "stdio", ...base } } }, null, 2);
    case "opencode":
      return JSON.stringify({
        mcp: {
          herald: { type: "local", command: ["herald", "mcp", "serve"], environment: env, enabled: true },
        },
      }, null, 2);
    case "codex": {
      const lines = ["[mcp_servers.herald]", 'command = "herald"', 'args = ["mcp", "serve"]', "", "[mcp_servers.herald.env]"];
      for (const [key, value] of Object.entries(env)) lines.push(`${key} = ${JSON.stringify(value)}`);
      return lines.join("\n");
    }
  }
}

function activeKey(key: { revoked_at?: string | null; expires_at?: string | null }, now = Date.now()) {
  if (key.revoked_at != null) return false;
  return !(key.expires_at != null && new Date(key.expires_at).getTime() <= now);
}

export default function Connect() {
  useLocale();
  const project = useProject();
  const me = useMe();
  const keys = useApiKeys();
  const oauthGrants = useOAuthGrants();
  const revokeGrant = useRevokeOAuthGrant();
  const [creating, setCreating] = useState(false);
  const [token, setToken] = useState<string | null>(null);
  const [client, setClient] = useState<ClientKey>("claude");
  const [scope, setScope] = useState<ConnectScope>("project");

  const origin = typeof window !== "undefined" ? window.location.origin : "https://mail.example.com";
  const env = useMemo(
    () => ({
      HERALD_API_KEY: token ?? "hk_live_...",
      HERALD_BASE_URL: origin,
      ...(scope === "project" && project ? { HERALD_PROJECT: project } : {}),
    }),
    [origin, project, scope, token],
  );
  const snippet = useMemo(() => snippetFor(client, env), [client, env]);

  if (keys.isError) return <ErrorState error={keys.error} retry={() => void keys.refetch()} />;
  if (!keys.data) return <Loading rows={4} />;

  const list = keys.data.data;
  const active = list.filter((k) => activeKey(k));
  const agentKeys = active
    .filter((k) => k.last_mcp_at != null)
    .toSorted((a, b) => new Date(b.last_mcp_at ?? 0).getTime() - new Date(a.last_mcp_at ?? 0).getTime());
  const latest = agentKeys[0];
  const selected = CLIENTS.find((c) => c.value === client) ?? FALLBACK_CLIENT;
  const configFile = scope === "project" ? selected.projectFile : selected.accountFile;
  const installCmd = scope === "project"
    ? `herald mcp install ${selected.install} --project ${project} --path ${selected.projectFile}`
    : `herald mcp install ${selected.install}`;
  const workspaces = me.data?.projects ?? [];

  return (
    <div className="connect-page grid min-w-0 grid-cols-1 gap-5" data-testid="connect-page">
      <PageHead
        eyebrow={t("Agent access")}
        title={t("Connect")}
        sub={t("Connect Claude Code, Codex, Cursor, OpenCode or VS Code to herald over MCP. Create a scoped token, copy a project or account config, and see when an agent last connected.")}
        actions={
          <Button onClick={() => setCreating(true)} data-testid="open-connect-token">
            <Plus />{t("Create agent token")}
          </Button>
        }
      />

      <div className="flow wire-up" data-sel data-off={!latest || undefined}>
        <div className="flow-line">
          <div className="flow-step"><ClientMark client={client} /><span>{t("Your agent")}</span><b>{selected.label}</b></div>
          <div className="flow-wire"><span>MCP</span></div>
          <div className="flow-step"><KeyRound aria-hidden="true" /><span>{t("Scoped token")}</span><b>{latest ? latest.name : t("not used yet")}</b></div>
          <div className="flow-wire"><span>{latest?.last_mcp_at ? formatRelative(latest.last_mcp_at) : t("never")}</span></div>
          <div className="flow-step">
            <Send aria-hidden="true" />
            <span>{scope === "project" ? t("Workspace") : t("Account scope")}</span>
            <b className={scope === "project" ? "mono" : undefined}>
              {scope === "project" ? project : tn(workspaces.length, "{count} workspace")}
            </b>
          </div>
        </div>
      </div>

      <section className="section min-w-0" aria-labelledby="connect-oauth-heading" data-testid="connect-oauth-section">
        <div className="section-head min-w-0 flex-wrap">
          <h2 id="connect-oauth-heading">{t("One-URL OAuth MCP")}</h2>
          <span className="meta">{t("OAuth 2.1 + PKCE + DCR")}</span>
        </div>
        <p className="text-sm text-fg-muted">
          {t("Modern MCP clients can connect with a single URL and sign in through your browser without copying an API key.")}
        </p>
        <div className="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-md border border-border bg-surface-muted px-3 py-2">
          <code className="mono min-w-0 break-all text-xs" data-testid="connect-mcp-oauth-url">{origin}/mcp</code>
          <CopyButton value={`${origin}/mcp`} label={t("Copy MCP URL")} />
        </div>
        <div className="mt-2 text-xs text-fg-subtle">
          {t("Discovery metadata:")} <span className="mono">{origin}/.well-known/oauth-protected-resource</span>
        </div>
      </section>

      <section className="section min-w-0" aria-labelledby="connect-token-heading">
        <div className="section-head">
          <h2 id="connect-token-heading"><span className="phase-n" aria-hidden="true">1</span>{t("Scoped token")}</h2>
          <span className="meta">{t("Read-only by default")}</span>
        </div>
        {token ? (
          <div className="notice t-vert" data-testid="connect-created-token">
            <div className="title">{t("New agent token created")}</div>
            <div className="text">
              {t("It is already filled into the client config below. Copy it now: herald stores only its hash and will not show it again.")}
            </div>
          </div>
        ) : (
          <p className="text-sm text-fg-muted">
            {t("Agent tokens default to the read scope so an agent can inspect mail, domains and events without sending or changing anything. Add write scopes only for agents that need them.")}
          </p>
        )}
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <Link to={`/p/${project}/api-keys`} className="link inline-flex min-h-6 items-center gap-1 py-0.5 text-sm">
            {t("Manage all API keys")} <ArrowUpRight size={14} />
          </Link>
        </div>
      </section>

      <section className="section min-w-0" aria-labelledby="connect-config-heading">
        <div className="section-head min-w-0 flex-wrap">
          <h2 id="connect-config-heading"><span className="phase-n" aria-hidden="true">2</span>{t("Client config")}</h2>
          <span className="meta mono min-w-0 break-all">POST {origin}/mcp</span>
        </div>
        <div className="mb-3 flex flex-wrap items-center justify-between gap-3" data-testid="connect-scope">
          <Seg
            label={t("Connection scope")}
            value={scope}
            onChange={setScope}
            options={[
              { value: "project", label: t("Project scope") },
              { value: "account", label: t("Account scope") },
            ]}
          />
          <span className="text-xs text-fg-muted">
            {scope === "project"
              ? t("Repo-local config pinned to workspace {project} via HERALD_PROJECT.", { project })
              : t("User-global config without a pinned project; each API key still scopes access to its workspace.")}
          </span>
        </div>
        <Tabs
          label={t("MCP clients")}
          idPrefix="connect-client"
          value={client}
          onChange={setClient}
          tabs={CLIENTS.map((c) => ({
            value: c.value,
            label: (
              <span className="inline-flex items-center gap-2">
                <ClientMark client={c.value} />
                <span>{c.label}</span>
              </span>
            ),
          }))}
        />
        <div role="tabpanel" id={`connect-client-panel-${client}`} aria-labelledby={`connect-client-${client}`} className="mt-3 grid min-w-0 gap-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="s mono min-w-0 break-all" data-testid="connect-config-file">{configFile}</span>
            <div className="flex items-center gap-2">
              <span className="inline-flex items-center gap-1.5 text-xs text-fg-subtle">
                <ClientMark client={client} />
                <span>{selected.label}</span>
              </span>
              <CopyButton value={snippet} label={t("Copy client config")} />
            </div>
          </div>
          <pre className="code min-w-0 max-w-full overflow-x-auto whitespace-pre rounded-md p-3 text-xs leading-relaxed" data-testid="client-snippet">{snippet}</pre>
          {scope === "account" && workspaces.length > 0 && (
            <div className="flex flex-wrap items-center gap-2 text-xs text-fg-muted" data-testid="connect-account-workspaces">
              <span>{t("Workspaces on this account:")}</span>
              {workspaces.map((w) => (
                <span key={w.slug} className="tag mono">{w.slug}</span>
              ))}
              <span>{t("Pass --profile or HERALD_PROJECT when targeting a specific workspace.")}</span>
            </div>
          )}
          <div className="list-foot">
            <span>
              {t("Or let the CLI write it for you:")} <span className="mono">{installCmd}</span> {t("(shows a diff, keeps existing settings, sets file mode 0600).")}
              {" "}{t("Remote clients can use the streamable HTTP endpoint")} <span className="mono">{origin}/mcp</span> {t("with the same token as Bearer.")}
            </span>
          </div>
        </div>
      </section>

      <section className="section min-w-0" aria-labelledby="connect-activity-heading" data-testid="agent-activity">
        <div className="section-head">
          <h2 id="connect-activity-heading">{t("Agent activity")}</h2>
          <span className="meta">{agentKeys.length > 0 ? (agentKeys.length === 1 ? t("1 key used by agents") : t("{count} keys used by agents", { count: formatNumber(agentKeys.length) })) : t("No agent yet")}</span>
        </div>
        <div className={"notice" + (latest ? " t-vert" : " t-argent")}>
          <div className="title">{latest ? t("Latest agent connection") : t("No agent has connected yet")}</div>
          <div className="text">
            {latest ? (
              <>
                <span className="mono">{latest.name}</span> · {latest.last_mcp_at ? formatRelative(latest.last_mcp_at) : t("Never")} · {t("MCP writes by this token appear in the audit log as agent.write.")}
              </>
            ) : (
              t("Create a token, add the client config, then ask the agent to list domains. Its first MCP request stamps the last-connected time here.")
            )}
          </div>
        </div>
      </section>

      <section className="section min-w-0" aria-labelledby="connect-keys-heading">
        <div className="section-head">
          <h2 id="connect-keys-heading"><span className="phase-n" aria-hidden="true">3</span>{t("Agent connections")}</h2>
          <span className="meta">{active.length === 1 ? t("1 active key") : t("{count} active keys", { count: formatNumber(active.length) })}</span>
        </div>
        {active.length === 0 ? (
          <Empty title={t("No active tokens")} action={<Button onClick={() => setCreating(true)}><Plus />{t("Create agent token")}</Button>}>
            {t("Create a scoped token above, then configure your MCP client.")}
          </Empty>
        ) : (
          <table className="table table-stack" aria-label={t("Agent connections")} data-testid="connect-keys-table">
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("Name and prefix")}</th>
                <th scope="col" data-sm="hide">{t("Scopes")}</th>
                <th scope="col" className="num">{t("Last agent connection")}</th>
              </tr>
            </thead>
            <tbody>
              {active.map((key) => (
                <tr key={key.id} data-testid="connect-key-row">
                  <td><Status status="enabled">{key.mode === "test" ? t("Test") : t("Active")}</Status></td>
                  <td>
                    <div className="two">
                      <span>{key.name}</span>
                      <span className="s mono" title={key.id}>{key.prefix}…</span>
                    </div>
                  </td>
                  <td data-sm="hide">
                    <span className="flex flex-wrap gap-1.5">
                      {key.scopes.map((s) => <span key={s} className="tag">{s}</span>)}
                    </span>
                  </td>
                  <td className="num subtle" data-testid="agent-last-connected" title={key.last_mcp_at ?? t("Never used")}>
                    {key.last_mcp_at ? formatRelative(key.last_mcp_at) : t("Never")}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>

      <section className="section min-w-0" aria-labelledby="connect-oauth-grants-heading" data-testid="connect-oauth-grants">
        <div className="section-head">
          <h2 id="connect-oauth-grants-heading">{t("Active OAuth grants")}</h2>
          <span className="meta">
            {oauthGrants.data ? formatNumber(oauthGrants.data.data.length) : "0"}
          </span>
        </div>
        {oauthGrants.isError ? (
          <ErrorState error={oauthGrants.error} retry={() => void oauthGrants.refetch()} />
        ) : !oauthGrants.data || oauthGrants.data.data.length === 0 ? (
          <p className="text-sm text-fg-muted">{t("No active OAuth grants yet. Authorize an MCP client via the URL above to manage it here.")}</p>
        ) : (
          <table className="table table-stack" aria-label={t("Active OAuth grants")} data-testid="oauth-grants-table">
            <thead>
              <tr>
                <th scope="col">{t("Client")}</th>
                <th scope="col">{t("Workspace")}</th>
                <th scope="col" data-sm="hide">{t("Scopes")}</th>
                <th scope="col" className="num">{t("Last used")}</th>
                <th scope="col" className="num">{t("Actions")}</th>
              </tr>
            </thead>
            <tbody>
              {oauthGrants.data.data.map((grant) => (
                <tr key={grant.id} data-testid="oauth-grant-row">
                  <td>
                    <div className="two">
                      <span>{grant.client_name}</span>
                      <span className="s mono">{grant.client_id}</span>
                    </div>
                  </td>
                  <td className="mono">{grant.project_slug}</td>
                  <td data-sm="hide">
                    <span className="flex flex-wrap gap-1.5">
                      {grant.scopes.map((s) => <span key={s} className="tag">{s}</span>)}
                    </span>
                  </td>
                  <td className="num subtle">{grant.last_used_at ? formatRelative(grant.last_used_at) : t("Never")}</td>
                  <td className="num">
                    <Button
                      variant="secondary"
                      size="sm"
                      disabled={revokeGrant.isPending}
                      onClick={() => revokeGrant.mutate(grant.id)}
                      data-testid={`revoke-oauth-grant-${grant.id}`}
                    >
                      {t("Revoke")}
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>

      <CreateKeyDialog
        open={creating}
        onOpenChange={setCreating}
        defaultScopes={["read"]}
        onCreated={(res) => setToken(res.key)}
      />
    </div>
  );
}
