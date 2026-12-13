import { Copy, ExternalLink, Plus, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useCreateProject, useDeleteProject, useOrganizationDetails, useProjects, useRenameProject } from "@/api/queries";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Button, buttonVariants } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { projectOrgIndex } from "@/lib/organizations";
import { useProject } from "@/lib/project";

type Project = Schemas["ProjectRecord"];

export const SLUG_SHAPE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

/** Mirrors the API slug rule, so the form can refuse before the call. */
export function slugValid(slug: string): boolean {
  return SLUG_SHAPE.test(slug);
}

/** The backend refuses both; the screen disables the button and says why. */
export function deleteBlock(slug: string, currentSlug: string, total: number): string | null {
  if (slug === currentSlug) return "This is the project you are in. Use a key from another project to delete it.";
  if (total <= 1) return "The instance's last project cannot be deleted.";
  return null;
}

/** ui.md 2.7: deleting a project requires typing its name, exactly. */
export function confirmMatches(typed: string, name: string): boolean {
  return typed === name;
}

const created = (iso: string) =>
  new Date(iso).toLocaleDateString("en-GB", { day: "numeric", month: "short", year: "numeric" });

function Row({ p, current, total, orgName }: { p: Project; current: string; total: number; orgName?: string }) {
  const rename = useRenameProject();
  const del = useDeleteProject();
  const [name, setName] = useState(p.name);
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const [error, setError] = useState<string | null>(null);
  const blocked = deleteBlock(p.slug, current, total);

  const save = (e: FormEvent) => {
    e.preventDefault();
    rename.mutate(
      { slug: p.slug, name: name.trim() },
      {
        onSuccess: () => toast.success("Project renamed", { description: name.trim() }),
        onError: (err) => toast.error("Could not rename the project", { description: err.message }),
      },
    );
  };
  const remove = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      await del.mutateAsync(p.slug);
      setOpen(false);
      toast.success("Project deleted", { description: `${p.name} and everything in it` });
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message} (${err.code})` : "The request failed.");
    }
  };

  return (
    <div className="card" data-testid="project-row">
      <div className="min-w-0">
        <div className="eyebrow-st">
          <span className="font-mono text-sm">{p.slug}</span>
          {p.slug === current && <span className="pill">current</span>}
          {orgName && (
            <span className="pill" data-testid="project-org" title={`Grouped in ${orgName}`}>
              {orgName}
            </span>
          )}
          <span className="subtle text-sm">created {created(p.created_at)}</span>
        </div>
        <form onSubmit={save} className="mt-2 flex flex-wrap items-center gap-2">
          <label className="sr-only" htmlFor={`name-${p.slug}`}>Name for {p.slug}</label>
          <Input id={`name-${p.slug}`} value={name} onChange={(e) => setName(e.target.value)} className="max-w-64" aria-invalid={name.trim() === ""} />
          <Button type="submit" variant="secondary" size="sm" disabled={name.trim() === "" || name.trim() === p.name || rename.isPending}>
            Save name
          </Button>
        </form>
        {blocked && <p className="subtle mt-2 text-sm">{blocked}</p>}
      </div>
      <div className="actions">
        <Link to={`/p/${p.slug}/overview`} className={buttonVariants({ variant: "secondary", size: "sm" })}>
          Open <ExternalLink size={14} />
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
          <Trash2 size={14} /> Delete
        </Button>
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-project-dialog">
            <DialogHeader>
              <DialogTitle className="text-lg font-semibold">Delete {p.name}?</DialogTitle>
              <DialogDescription>
                This cannot be undone. {p.name} and everything in it - its keys, domains, emails, events and
                suppressions - is deleted.
              </DialogDescription>
            </DialogHeader>
            <form className="grid gap-4" id={`delete-project-form-${p.slug}`} onSubmit={(e) => void remove(e)}>
              <div className="field">
                <Label htmlFor={`dp-confirm-${p.slug}`}>Type {p.name} to confirm</Label>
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
                Cancel
              </Button>
              <Button
                type="submit"
                form={`delete-project-form-${p.slug}`}
                variant="danger"
                disabled={!confirmMatches(typed, p.name) || del.isPending}
                data-testid="delete-project-submit"
              >
                Delete project
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      </div>
    </div>
  );
}

export default function Projects() {
  const current = useProject();
  const projects = useProjects();
  const orgDetails = useOrganizationDetails();
  const orgIndex = projectOrgIndex(orgDetails.data ?? []);
  const create = useCreateProject();
  const [slug, setSlug] = useState("");
  const [name, setName] = useState("");
  const [firstKey, setFirstKey] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  const slugOk = slug === "" || slugValid(slug);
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
          setCopied(false);
        },
        onError: (err) => toast.error("Could not create the project", { description: err.message }),
      },
    );
  };

  if (projects.isError) return <ErrorState error={projects.error} retry={() => void projects.refetch()} />;
  if (!projects.data) return <Loading rows={3} />;
  const list = projects.data.data;

  return (
    <>
      <PageHead
        title="Projects"
        sub="Every project on this instance. An admin key manages them; each project has its own domains, keys, mail and suppressions."
        actions={<CurlButton path="/v1/projects" />}
      />
      {firstKey && (
        <section className="card" data-testid="first-key" aria-label="First API key">
          <div className="min-w-0">
            <div className="eyebrow-st"><span className="pill">shown once</span></div>
            <h2 className="mt-2">First key for the new project</h2>
            <p className="text-sm text-fg-muted">Copy it now. herald stores only its hash, so it cannot be shown again.</p>
            <code className="mt-3 block break-all font-mono text-sm">{firstKey}</code>
          </div>
          <div className="actions">
            <Button
              size="sm"
              onClick={() => {
                void navigator.clipboard.writeText(firstKey).then(() => setCopied(true));
              }}
            >
              <Copy size={14} /> {copied ? "Copied" : "Copy key"}
            </Button>
            <Button variant="secondary" size="sm" onClick={() => setFirstKey(null)}>Done</Button>
          </div>
        </section>
      )}
      <div data-testid="projects-list" className="grid gap-3">
        {list.length === 0 ? (
          <Empty title="No projects yet">Create the first project below; it starts with one admin API key.</Empty>
        ) : (
          list.map((p) => <Row key={p.slug} p={p} current={current} total={list.length} orgName={orgIndex.get(p.id)?.orgName} />)
        )}
      </div>
      <section className="section" aria-label="New project">
        <div className="section-head"><h2>New project</h2></div>
        <form onSubmit={submit} className="card grid gap-3">
          <div className="grid gap-1.5">
            <label htmlFor="project-name">Name</label>
            <Input id="project-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Northwind" className="max-w-md" />
          </div>
          <div className="grid gap-1.5">
            <label htmlFor="project-slug">Slug</label>
            <Input
              id="project-slug"
              value={slug}
              onChange={(e) => setSlug(e.target.value)}
              placeholder="northwind"
              autoComplete="off"
              spellCheck={false}
              aria-invalid={!slugOk}
              aria-describedby={!slugOk ? "slug-error" : undefined}
              className="max-w-md font-mono"
              data-testid="project-slug"
            />
            {!slugOk
              ? <p id="slug-error" role="alert" className="text-sm text-fg-muted">Lowercase letters, digits and hyphens; starts and ends with a letter or digit.</p>
              : <p className="text-sm text-fg-muted">Used in the dashboard address and the Herald-Project header.</p>}
          </div>
          <div>
            <Button type="submit" disabled={!slugValid(slug) || name.trim() === "" || create.isPending} data-testid="create-project">
              <Plus size={16} /> Create project
            </Button>
          </div>
        </form>
      </section>
    </>
  );
}
