import { Copy, ExternalLink, Plus, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useOrganizationDetails } from "@/api/queries/organizations";
import { useCreateProject, useDeleteProject, useProjects, useRenameProject } from "@/api/queries/projects";
import { CopyButton } from "@/components/brand/copy-button";
import { Arms } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Button, buttonVariants } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { getLocale, t, useLocale } from "@/lib/i18n";
import { projectOrgIndex } from "@/lib/organizations";
import { slugifyProjectName, useProject } from "@/lib/project";

type Project = Schemas["ProjectRecord"];

export const SLUG_SHAPE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

/** Mirrors the API slug rule, so the form can refuse before the call. */
export function slugValid(slug: string): boolean {
  return SLUG_SHAPE.test(slug);
}

/** The backend refuses both footguns. Only the current-project case is
 *  knowable here: the list is tenancy-filtered, so its length is not the
 *  instance's project count; the backend still rejects the true last project. */
export function deleteBlock(slug: string, currentSlug: string): string | null {
  if (slug === currentSlug) return t("This is the project you are in. Switch to another project to delete it.");
  return null;
}

/** ui.md 2.7: deleting a project requires typing its name, exactly. */
export function confirmMatches(typed: string, name: string): boolean {
  return typed === name;
}

const created = (iso: string) =>
  new Date(iso).toLocaleDateString(getLocale() === "cs" ? "cs-CZ" : "en-GB", { day: "numeric", month: "short", year: "numeric" });

function Row({ p, current, orgName }: { p: Project; current: string; orgName?: string }) {
  useLocale();
  const rename = useRenameProject();
  const del = useDeleteProject();
  const [name, setName] = useState(p.name);
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const [error, setError] = useState<string | null>(null);
  const blocked = deleteBlock(p.slug, current);

  const save = (e: FormEvent) => {
    e.preventDefault();
    rename.mutate(
      { slug: p.slug, name: name.trim() },
      {
        onSuccess: () => toast.success(t("Project renamed"), { description: name.trim() }),
        onError: (err) => toast.error(t("Could not rename the project"), { description: err.message }),
      },
    );
  };
  const remove = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      await del.mutateAsync(p.slug);
      setOpen(false);
      toast.success(t("Project deleted"), { description: t("{name} and everything in it", { name: p.name }) });
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed."));
    }
  };

  return (
    <div className="card record" data-testid="project-row">
      <div className="record-plate"><Arms name={p.slug} /></div>
      <div className="min-w-0">
        <div className="eyebrow-st">
          <span className="inline-flex items-center gap-1 font-mono text-sm">{p.slug}<CopyButton value={p.slug} label={t("Copy slug")} /></span>
          {p.slug === current && <span className="pill">{t("current")}</span>}
          {orgName && (
            <span className="pill" data-testid="project-org" title={t("Grouped in {org}", { org: orgName })}>
              {orgName}
            </span>
          )}
          <span className="subtle text-sm">{t("created {when}", { when: created(p.created_at) })}</span>
        </div>
        <form onSubmit={save} className="mt-2 flex flex-wrap items-center gap-2">
          <label className="sr-only" htmlFor={`name-${p.slug}`}>{t("Name for {slug}", { slug: p.slug })}</label>
          <Input id={`name-${p.slug}`} value={name} onChange={(e) => setName(e.target.value)} className="max-w-64" aria-invalid={name.trim() === ""} />
          <Button type="submit" variant="secondary" size="sm" disabled={name.trim() === "" || name.trim() === p.name || rename.isPending}>
            {t("Save name")}
          </Button>
        </form>
        {blocked && <p className="subtle mt-2 text-sm">{blocked}</p>}
      </div>
      <div className="actions">
        <Link to={`/p/${p.slug}/overview`} className={buttonVariants({ variant: "secondary", size: "sm" })}>
          {t("Open")} <ExternalLink size={14} />
        </Link>
        <Button
          variant="secondary"
          size="sm"
          disabled={blocked !== null}
          title={blocked ?? undefined}
          onClick={() => {
            setTyped("");
            setError(null);
            setOpen(true);
          }}
          data-testid="delete-project"
        >
          <Trash2 size={14} /> {t("Delete")}
        </Button>
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-project-dialog">
            <DialogHeader>
              <DialogTitle className="text-lg font-semibold">{t("Delete {name}?", { name: p.name })}</DialogTitle>
              <DialogDescription>
                {t("This cannot be undone. {name} and everything in it - its keys, domains, emails, events and suppressions - is deleted.", { name: p.name })}
              </DialogDescription>
            </DialogHeader>
            <form className="grid gap-4" id={`delete-project-form-${p.slug}`} onSubmit={(e) => void remove(e)}>
              <div className="field">
                <Label htmlFor={`dp-confirm-${p.slug}`}>{t("Type {name} to confirm", { name: p.name })}</Label>
                <Input
                  id={`dp-confirm-${p.slug}`}
                  autoComplete="off"
                  spellCheck={false}
                  value={typed}
                  onChange={(e) => setTyped(e.target.value)}
                  data-testid="delete-project-confirm"
                />
              </div>
              {error && (
                <p className="text-sm text-gules-text" role="alert">
                  {error}
                </p>
              )}
            </form>
            <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
              <Button variant="secondary" onClick={() => setOpen(false)}>
                {t("Cancel")}
              </Button>
              <Button
                type="submit"
                form={`delete-project-form-${p.slug}`}
                variant="danger"
                disabled={!confirmMatches(typed, p.name) || del.isPending}
                data-testid="delete-project-submit"
              >
                {t("Delete project")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      </div>
    </div>
  );
}

export default function Projects() {
  useLocale();
  const current = useProject();
  const projects = useProjects();
  const orgDetails = useOrganizationDetails();
  const orgIndex = projectOrgIndex(orgDetails.data ?? []);
  const create = useCreateProject();
  const [slug, setSlug] = useState("");
  const [name, setName] = useState("");
  const [slugTouched, setSlugTouched] = useState(false);
  const [firstKey, setFirstKey] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  const slugOk = slug === "" || slugValid(slug);
  const onName = (value: string) => {
    setName(value);
    if (!slugTouched) setSlug(slugifyProjectName(value));
  };
  const onSlug = (value: string) => {
    if (value === "") {
      setSlugTouched(false);
      setSlug(slugifyProjectName(name));
    } else {
      setSlugTouched(true);
      setSlug(value);
    }
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!slugValid(slug) || name.trim() === "") return;
    create.mutate(
      { slug, name: name.trim() },
      {
        onSuccess: (d) => {
          setFirstKey(d.api_key.key);
          setSlug("");
          setName("");
          setSlugTouched(false);
          setCopied(false);
        },
        onError: (err) => toast.error(t("Could not create the project"), { description: err.message }),
      },
    );
  };

  if (projects.isError) return <ErrorState error={projects.error} retry={() => void projects.refetch()} />;
  if (!projects.data) return <Loading rows={3} />;
  const list = projects.data.data;

  return (
    <>
      <PageHead
        title={t("Projects")}
        sub={t("Isolated workspaces with their own domains, keys, mail history, and suppression lists.")}
        actions={<CurlButton path="/v1/projects" />}
      />
      {firstKey && (
        <section className="card" data-testid="first-key" aria-label={t("First API key")}>
          <div className="min-w-0">
            <div className="eyebrow-st"><span className="pill">{t("shown once")}</span></div>
            <h2 className="mt-2">{t("First key for the new project")}</h2>
            <p className="text-sm text-fg-muted">{t("Copy it now. herald stores only its hash, so it cannot be shown again.")}</p>
            <code className="mt-3 block break-all font-mono text-sm">{firstKey}</code>
          </div>
          <div className="actions">
            <Button
              size="sm"
              onClick={() => {
                void navigator.clipboard.writeText(firstKey).then(() => setCopied(true));
              }}
            >
              <Copy size={14} /> {copied ? t("Copied") : t("Copy key")}
            </Button>
            <Button variant="secondary" size="sm" onClick={() => setFirstKey(null)}>{t("Done")}</Button>
          </div>
        </section>
      )}
      <div data-testid="projects-list" className="grid gap-3">
        {list.length === 0 ? (
          <Empty title={t("No projects yet")}>{t("Create a project below; it starts with one admin API key.")}</Empty>
        ) : (
          list.map((p) => <Row key={p.slug} p={p} current={current} orgName={orgIndex.get(p.id)?.orgName} />)
        )}
      </div>
      <section className="section" aria-label={t("New project")}>
        <div className="section-head"><h2>{t("New project")}</h2></div>
        <form onSubmit={submit} className="askbar">
          <div className="field">
            <label htmlFor="project-name">{t("Name")}</label>
            <Input id="project-name" value={name} onChange={(e) => onName(e.target.value)} placeholder="Northwind" />
          </div>
          <div className="field">
            <label htmlFor="project-slug">{t("Slug")}</label>
            <Input
              id="project-slug"
              value={slug}
              onChange={(e) => onSlug(e.target.value)}
              placeholder="northwind"
              autoComplete="off"
              spellCheck={false}
              aria-invalid={!slugOk}
              aria-describedby={!slugOk ? "slug-error" : undefined}
              className="font-mono"
              data-testid="project-slug"
            />
          </div>
          <div className="actions">
            <Button type="submit" disabled={!slugValid(slug) || name.trim() === "" || create.isPending} data-testid="create-project">
              <Plus size={16} /> {t("Create project")}
            </Button>
          </div>
          <div className="field-help">
            {!slugOk
              ? <p id="slug-error" role="alert" className="text-sm text-fg-muted">{t("Lowercase letters, digits and hyphens; starts and ends with a letter or digit.")}</p>
              : <p className="text-sm text-fg-muted">{t("Used in the dashboard address and the Herald-Project header.")}</p>}
          </div>
        </form>
      </section>
    </>
  );
}
