import { Command } from "cmdk";
import { ArrowRight, CornerDownLeft, FlaskConical, Globe, Moon, Search, Send, Sun } from "lucide-react";
import { useState } from "react";
import { useLocation, useNavigate } from "react-router";

import { useMe } from "@/api/queries";
import { Blazon, Kbd } from "@/components/brand/marks";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { modeSuffix, useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { useTheme } from "@/lib/theme";

import { ALL_NAV, routeForId } from "./nav";

/** Ctrl K: go to a screen, open an id, search emails, run an action. */
export function Palette({ open, onOpenChange, onSendTest }: { open: boolean; onOpenChange: (o: boolean) => void; onSendTest: () => void }) {
  const project = useProject();
  const navigate = useNavigate();
  const location = useLocation();
  const me = useMe();
  const { toggle, resolved } = useTheme();
  const mode = useMode();
  const [q, setQ] = useState("");
  const go = (path: string) => {
    onOpenChange(false);
    setQ("");
    void navigate(path);
  };
  const toggleMode = () => {
    const search = new URLSearchParams(location.search);
    const toTest = mode !== "test";
    if (toTest) search.set("mode", "test");
    else search.delete("mode");
    const qs = search.toString();
    // The sandbox exists only in Test; leaving it for Live lands on Emails.
    if (!toTest && location.pathname.endsWith("/sandbox")) go(`/p/${project}/emails${qs ? `?${qs}` : ""}`);
    else go(`${location.pathname}${qs ? `?${qs}` : ""}`);
  };
  const idRoute = routeForId(q.trim());
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent showCloseButton={false} className="palette top-[12vh] max-w-[min(680px,calc(100vw-32px))] translate-y-0 gap-0 rounded-[20px] p-0 sm:max-w-[680px]" data-testid="palette">
        <DialogTitle className="sr-only">Search or jump to</DialogTitle>
        <Command label="Search or jump to" loop>
          <div className="palette-input">
            <Search size={20} className="text-fg-subtle" />
            <Command.Input value={q} onValueChange={setQ} placeholder="Search emails, open an id, or type a command" className="h-full flex-1 bg-transparent text-[18px] outline-none placeholder:text-fg-subtle" />
          </div>
          <Command.List className="palette-body">
            <Command.Empty className="px-4 py-6 text-fg-muted">Nothing matches. Try an id like em_2xK9fQ7mRw4k.</Command.Empty>
            {idRoute && (
              <Command.Group heading="Open" className="palette-group-wrap">
                <Command.Item value={`open ${q}`} onSelect={() => go(`/p/${project}/${idRoute}${modeSuffix(mode)}`)} className="palette-item">
                  <ArrowRight size={18} /> <span className="mono">{q.trim()}</span><span className="s">Open</span>
                </Command.Item>
              </Command.Group>
            )}
            {q.trim().length > 1 && !idRoute && (
              <Command.Group heading="Search" className="palette-group-wrap">
                <Command.Item value={`search emails ${q}`} onSelect={() => go(`/p/${project}/emails?q=${encodeURIComponent(q.trim())}${mode === "test" ? "&mode=test" : ""}`)} className="palette-item">
                  <Search size={18} /> <span className="trunc">Emails matching “{q.trim()}”</span><span className="s">Recipient, subject, tag</span>
                </Command.Item>
              </Command.Group>
            )}
            <Command.Group heading="Go to" className="palette-group-wrap">
              {ALL_NAV.filter((n) => n.key !== "sandbox" || mode === "test").map((n) => (
                <Command.Item key={n.key} value={`go ${n.label}`} onSelect={() => go(`/p/${project}/${n.path}${modeSuffix(mode)}`)} className="palette-item">
                  <n.icon size={18} strokeWidth={1.5} /> <span>{n.label}</span>
                  {n.hotkey && <span className="s"><Kbd>G</Kbd> <Kbd>{n.hotkey.toUpperCase()}</Kbd></span>}
                </Command.Item>
              ))}
            </Command.Group>
            <Command.Group heading="Actions" className="palette-group-wrap">
              <Command.Item value="send test email" onSelect={() => { onOpenChange(false); onSendTest(); }} className="palette-item">
                <Send size={18} strokeWidth={1.5} /> <span>Send test email</span><span className="s">POST /v1/emails</span>
              </Command.Item>
              <Command.Item value="add domain set up" onSelect={() => go(`/p/${project}/setup`)} className="palette-item">
                <Globe size={18} strokeWidth={1.5} /> <span>Add a sending domain</span><span className="s">POST /v1/domains</span>
              </Command.Item>
              <Command.Item value="toggle live test mode sandbox" onSelect={toggleMode} className="palette-item">
                <FlaskConical size={18} strokeWidth={1.5} /> <span>Switch to {mode === "test" ? "Live" : "Test"} mode</span>
                <span className="s">{mode === "test" ? "Live traffic" : "Sandbox traffic"}</span>
              </Command.Item>
              <Command.Item value="toggle theme dark light" onSelect={() => { toggle(); onOpenChange(false); }} className="palette-item">
                {resolved === "dark" ? <Sun size={18} strokeWidth={1.5} /> : <Moon size={18} strokeWidth={1.5} />} <span>Switch to {resolved === "dark" ? "light" : "dark"} theme</span>
              </Command.Item>
            </Command.Group>
            {(me.data?.projects.length ?? 0) > 1 && (
              <Command.Group heading="Projects" className="palette-group-wrap">
                {me.data?.projects.map((p) => (
                  <Command.Item key={p.slug} value={`project ${p.name}`} onSelect={() => go(`/p/${p.slug}/overview`)} className="palette-item">
                    <Blazon name={p.name} /> <span>{p.name}</span><span className="s capitalize">{p.role}</span>
                  </Command.Item>
                ))}
              </Command.Group>
            )}
          </Command.List>
          <div className="palette-foot">
            <span><Kbd>↑</Kbd><Kbd>↓</Kbd> to move</span>
            <span><Kbd><CornerDownLeft size={11} /></Kbd> to open</span>
            <span><Kbd>Esc</Kbd> to close</span>
          </div>
        </Command>
      </DialogContent>
    </Dialog>
  );
}
