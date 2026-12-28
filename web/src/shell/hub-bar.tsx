import { Link } from "react-router";

import { tText, useLocale } from "@/lib/i18n";
import { modeSuffix, useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";

import { prefetchRoute } from "@/router";

import { hubForPath } from "./nav";

/**
 * Secondary navigation for a hub: one sidebar entry, its pages as tabs.
 * Sub-pages stay at their existing URLs and keep their query state.
 */
export function HubBar({ relPath }: { relPath: string }) {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const testMode = mode === "test";
  const match = hubForPath(relPath, testMode);
  if (!match) return null;
  const { hub, tab: active } = match;
  const tabs = hub.tabs.filter((tab) => !tab.testOnly || testMode);
  return (
    <div className="hub-bar">
      <div className="hub-bar-inner">
        <nav className="hub-tabs" aria-label={tText(hub.label)} data-testid={`hub-${hub.key}`}>
          {tabs.map((tab) => {
            const activeTab = active.key === tab.key;
            return (
              <Link
                key={tab.key}
                to={`/p/${project}/${tab.path}${modeSuffix(mode)}`}
                className="tab"
                aria-current={activeTab ? "page" : undefined}
                data-testid={tab.testId ?? `hub-tab-${tab.key}`}
                onMouseEnter={() => prefetchRoute(tab.path)}
                onFocus={() => prefetchRoute(tab.path)}
              >
                {tText(tab.label)}
              </Link>
            );
          })}
        </nav>
      </div>
    </div>
  );
}
