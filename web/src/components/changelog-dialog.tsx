import { ArrowUpRight } from "lucide-react";

import { useChangelog } from "@/api/queries/stats";
import { Empty, ErrorState, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatVersion } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";

function versionMatches(releaseVersion: string, currentVersion?: string): boolean {
  if (!currentVersion) return false;
  return releaseVersion.replace(/^v/, "") === currentVersion.replace(/^v/, "");
}

export function ChangelogDialog({
  open,
  onOpenChange,
  currentVersion,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  currentVersion?: string;
}) {
  useLocale();
  const changelog = useChangelog(open);
  const running = changelog.data?.current_version ?? currentVersion ?? "dev";
  const releases = changelog.data?.releases ?? [];
  const releasesUrl = changelog.data?.releases_url ?? "https://github.com/Dvorinka/herald/releases";

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        className="max-h-[calc(100dvh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-2xl"
        data-testid="changelog-dialog"
      >
        <DialogHeader>
          <div className="flex flex-wrap items-center gap-2">
            <DialogTitle className="text-lg font-semibold">{t("Release history")}</DialogTitle>
            <span className="pill mono">{formatVersion(running)}</span>
          </div>
          <DialogDescription>
            {t("Release notes bundled with this herald server and published to GitHub Releases with every tagged version.")}
          </DialogDescription>
        </DialogHeader>

        {changelog.isError ? (
          <ErrorState error={changelog.error} retry={() => void changelog.refetch()} />
        ) : changelog.isPending ? (
          <Loading rows={4} />
        ) : releases.length === 0 ? (
          <Empty title={t("No changelog entries yet")}>
            {t("Tagged releases publish their notes on GitHub Releases.")}
          </Empty>
        ) : (
          <div className="grid gap-4">
            {releases.map((rel) => {
              const isRunning = !rel.unreleased && versionMatches(rel.version, running);
              return (
                <article
                  key={rel.version}
                  className="card grid gap-3 p-4"
                  data-testid="changelog-release"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-2">
                      <h3 className="text-base font-semibold mono">{rel.unreleased ? t("Unreleased") : rel.version}</h3>
                      {isRunning && <span className="tag t-vert">{t("Running")}</span>}
                      {rel.unreleased && <span className="tag">{t("Preview")}</span>}
                    </div>
                    {rel.date && <span className="text-xs text-fg-subtle mono">{rel.date}</span>}
                  </div>
                  <div className="grid gap-3">
                    {rel.sections.map((sec) => (
                      <div key={sec.heading} className="grid gap-1.5">
                        <h4 className="text-xs font-semibold uppercase tracking-wide text-fg-muted">{tText(sec.heading)}</h4>
                        <ul className="grid gap-1.5 ps-4 text-sm text-fg-muted list-disc">
                          {sec.items.map((item) => (
                            <li key={item} className="leading-relaxed">{item}</li>
                          ))}
                        </ul>
                      </div>
                    ))}
                  </div>
                </article>
              );
            })}
          </div>
        )}

        <DialogFooter className="flex-wrap items-center justify-between gap-2 sm:justify-between">
          <a
            href={releasesUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="link inline-flex min-h-8 items-center gap-1 text-sm"
            data-testid="changelog-github-link"
          >
            {t("View on GitHub Releases")} <ArrowUpRight size={14} aria-hidden="true" />
          </a>
          <Button variant="secondary" onClick={() => onOpenChange(false)} data-testid="changelog-close">
            {t("Close")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
