import { Link } from "react-router";
import { ArrowUpRight, KeyRound, Plus, Send, SquareTerminal } from "lucide-react";
import { useMemo, useState } from "react";

import { useApiKeys } from "@/api/queries/api-keys";
import { CopyButton } from "@/components/brand/copy-button";
import { Status } from "@/components/brand/marks";
import { Empty, ErrorState, Loading, PageHead, Tabs } from "@/components/common";
import { Button } from "@/components/ui/button";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

import { CreateKeyDialog } from "./api-keys";

type ClientKey = "claude" | "codex" | "cursor" | "opencode" | "vscode";

interface ClientOption {
  value: ClientKey;
  label: string;
  file: string;
  install: string;
}

const FALLBACK_CLIENT: ClientOption = { value: "claude", label: "Claude Code", file: "~/.claude.json", install: "claude" };

const CLIENTS: ClientOption[] = [
  FALLBACK_CLIENT,
  { value: "codex", label: "Codex", file: "~/.codex/config.toml", install: "codex" },
  { value: "cursor", label: "Cursor", file: "~/.cursor/mcp.json", install: "cursor" },
  { value: "opencode", label: "OpenCode", file: "~/.config/opencode/opencode.json", install: "opencode" },
  { value: "vscode", label: "VS Code", file: ".vscode/mcp.json", install: "vscode" },
];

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
  const keys = useApiKeys();
  const [creating, setCreating] = useState(false);
  const [token, setToken] = useState<string | null>(null);
  const [client, setClient] = useState<ClientKey>("claude");

  const origin = typeof window !== "undefined" ? window.location.origin : "https://mail.example.com";
  const env = useMemo(
    () => ({
      HERALD_API_KEY: token ?? "hk_live_...",
      HERALD_BASE_URL: origin,
      ...(project ? { HERALD_PROJECT: project } : {}),
    }),
    [origin, project, token],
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

  return (
    <div className="connect-page grid min-w-0 grid-cols-1 gap-5" data-testid="connect-page">
      <PageHead
        eyebrow={t("Agent access")}
        title={t("Connect")}
        sub={t("Connect Claude Code, Codex, Cursor, OpenCode or VS Code to herald over MCP. Create a scoped token, copy a client config, and see when an agent last connected.")}
        actions={
          <Button onClick={() => setCreating(true)} data-testid="open-connect-token">
            <Plus />{t("Create agent token")}
          </Button>
        }
      />

      <div className="flow wire-up" data-sel data-off={!latest || undefined}>
        <div className="flow-line">
          <div className="flow-step"><SquareTerminal aria-hidden="true" /><span>{t("Your agent")}</span><b>{selected.label}</b></div>
          <div className="flow-wire"><span>MCP</span></div>
          <div className="flow-step"><KeyRound aria-hidden="true" /><span>{t("Scoped token")}</span><b>{latest ? latest.name : t("not used yet")}</b></div>
          <div className="flow-wire"><span>{latest?.last_mcp_at ? formatRelative(latest.last_mcp_at) : t("never")}</span></div>
          <div className="flow-step"><Send aria-hidden="true" /><span>{t("Workspace")}</span><b className="mono">{project}</b></div>
        </div>
      </div>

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
        <Tabs
          label={t("MCP clients")}
          idPrefix="connect-client"
          value={client}
          onChange={setClient}
          tabs={CLIENTS.map((c) => ({ value: c.value, label: c.label }))}
        />
        <div role="tabpanel" id={`connect-client-panel-${client}`} aria-labelledby={`connect-client-${client}`} className="mt-3 grid min-w-0 gap-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="s mono min-w-0 break-all">{selected.file}</span>
            <div className="flex items-center gap-2">
              <span className="text-xs text-fg-subtle">{selected.label}</span>
              <CopyButton value={snippet} label={t("Copy client config")} />
            </div>
          </div>
          <pre className="code min-w-0 max-w-full overflow-x-auto whitespace-pre rounded-md p-3 text-xs leading-relaxed" data-testid="client-snippet">{snippet}</pre>
          <div className="list-foot">
            <span>
              {t("Or let the CLI write it for you:")} <span className="mono">herald mcp install {selected.install}</span> {t("(shows a diff, keeps existing settings, sets file mode 0600).")}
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

      <CreateKeyDialog
        open={creating}
        onOpenChange={setCreating}
        defaultScopes={["read"]}
        onCreated={(res) => setToken(res.key)}
      />
    </div>
  );
}
