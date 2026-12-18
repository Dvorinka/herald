import { Copy, Plus } from "lucide-react";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { useCreateProject, useLogout } from "@/api/queries";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t, useLocale } from "@/lib/i18n";
import { projectSlugValid, slugifyProjectName } from "@/lib/project";

/** The one-time first key, held by the parent until dismissed: creating the
 *  project invalidates /v1/me, which would otherwise redirect past it. */
export function FirstKeyCard({ apiKey, onDone }: { apiKey: string; onDone: () => void }) {
  useLocale();
  const [copied, setCopied] = useState(false);
  return (
    <section className="card" data-testid="first-key" aria-label={t("First API key")}>
      <div className="eyebrow-st"><span className="pill">{t("shown once")}</span></div>
      <h2 className="mt-2">{t("First key for the new project")}</h2>
      <p className="text-sm text-fg-muted">{t("Copy it now. herald stores only its hash, so it cannot be shown again.")}</p>
      <code className="mt-3 block break-all font-mono text-sm">{apiKey}</code>
      <div className="actions mt-4">
        <Button
          size="sm"
          onClick={() => {
            void navigator.clipboard.writeText(apiKey).then(() => setCopied(true));
          }}
        >
          <Copy size={14} /> {copied ? t("Copied") : t("Copy key")}
        </Button>
        <Button variant="secondary" size="sm" onClick={onDone}>{t("Done")}</Button>
      </div>
    </section>
  );
}

/** Name + slug form for the first project. The slug autogenerates from the
 *  name until the user edits it by hand (clearing it resumes generation).
 *  `onSkip` renders the not-forced escape hatch into the projectless
 *  dashboard; `showSignOut` adds the sign-out beside the submit. */
export function FirstProjectForm({
  onCreated,
  onSkip,
  showSignOut = false,
}: {
  onCreated: (apiKey: string) => void;
  onSkip?: (() => void) | undefined;
  showSignOut?: boolean;
}) {
  useLocale();
  const create = useCreateProject();
  const logout = useLogout();
  const [name, setName] = useState("");
  const [slug, setSlug] = useState("");
  const [slugTouched, setSlugTouched] = useState(false);

  const slugOk = slug === "" || projectSlugValid(slug);
  const onName = (value: string) => {
    setName(value);
    if (!slugTouched) setSlug(slugifyProjectName(value));
  };
  const onSlug = (value: string) => {
    setSlug(value);
    if (value === "") {
      setSlugTouched(false);
      setSlug(slugifyProjectName(name));
    } else {
      setSlugTouched(true);
    }
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!projectSlugValid(slug) || name.trim() === "") return;
    create.mutate(
      { slug, name: name.trim() },
      {
        onSuccess: (d) => {
          setName("");
          setSlug("");
          setSlugTouched(false);
          onCreated(d.api_key.key);
        },
        onError: (err) => toast.error(t("Could not create the project"), { description: err.message }),
      },
    );
  };

  return (
    <form onSubmit={submit} className="grid gap-5" data-testid="first-project-form" noValidate>
      <div className="grid gap-2">
        <Label htmlFor="first-project-name">{t("Name")}</Label>
        <Input id="first-project-name" value={name} onChange={(e) => onName(e.target.value)} placeholder="Northwind" autoComplete="off" data-testid="first-project-name" />
      </div>
      <div className="grid gap-2">
        <Label htmlFor="first-project-slug">{t("Slug")}</Label>
        <Input
          id="first-project-slug"
          value={slug}
          onChange={(e) => onSlug(e.target.value)}
          placeholder="northwind"
          autoComplete="off"
          spellCheck={false}
          aria-invalid={!slugOk}
          aria-describedby={!slugOk ? "first-slug-error" : undefined}
          className="font-mono"
          data-testid="first-project-slug"
        />
        {!slugOk
          ? <p id="first-slug-error" role="alert" className="text-sm text-fg-muted">{t("Lowercase letters, digits and hyphens; starts and ends with a letter or digit.")}</p>
          : <p className="text-sm text-fg-muted">{t("Used in the dashboard address and the Herald-Project header.")}</p>}
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" disabled={!projectSlugValid(slug) || name.trim() === "" || create.isPending} data-testid="create-first-project">
          <Plus size={16} /> {t("Create project")}
        </Button>
        {onSkip && (
          <Button type="button" variant="secondary" onClick={onSkip} data-testid="skip-first-project">
            {t("Skip for now")}
          </Button>
        )}
        {showSignOut && (
          <Button
            type="button"
            variant="secondary"
            disabled={logout.isPending}
            onClick={() => logout.mutate()}
            data-testid="no-projects-sign-out"
          >
            {t("Sign out")}
          </Button>
        )}
      </div>
    </form>
  );
}
