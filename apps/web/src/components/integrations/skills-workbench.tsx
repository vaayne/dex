import { useEffect, useMemo, useRef, useState, type ReactNode, type Ref } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  BookOpen,
  ChevronRight,
  ExternalLink,
  FileCode2,
  FileText,
  Pencil,
  Plus,
  Trash2,
} from "lucide-react";
import {
  getBotIntegrationsQueryKey,
  getBotSkillQueryKey,
  getSharedIntegrationsQueryKey,
  getSharedSkillQueryKey,
} from "../../api/generated/@tanstack/react-query.gen";
import {
  createBotSkill,
  createSharedSkill,
  deleteBotSkill,
  deleteSharedSkill,
  getBotSkill,
  getSharedSkill,
  searchSkillCatalog,
  updateBotSkill,
  updateSharedSkill,
} from "../../api/generated/sdk.gen";
import type { BotIntegrations, Skill, SkillCatalogEntry, SkillScope } from "../../api/generated/types.gen";
import { useApp } from "../../lib/app-state";
import { errorText } from "../../lib/queries";
import { skillSource, stripSkillFrontmatter, validSkillDirectory } from "../../lib/skill-install";
import { cn } from "../../lib/utils";
import { Confirm } from "../confirm";
import { AdaptiveOverlay, SettingsDrawer } from "../dialog";
import { Failure, Loading, Spinner } from "../feedback";
import { Field, Input, Textarea } from "../form";
import { MarkdownBody } from "../markdown-body";
import { Mono, Note, Panel } from "../page";
import { Button } from "../ui/button";
import { StatusBadge } from "../ui/status-badge";
import {
  AttentionBanner,
  CopyChip,
  ScopeBadge,
  WorkbenchEmpty,
  WorkbenchFilterPills,
  WorkbenchSearch,
  workbenchIconTile,
} from "./workbench";

export type SkillsWorkbenchScope = { kind: "shared" } | { kind: "bot"; botId: string };

function useDebouncedSearch() {
  const [text, setText] = useState("");
  const [q, setQuery] = useState("");
  const trimmed = text.trim();

  useEffect(() => {
    if (trimmed === q) return;

    const timer = setTimeout(() => setQuery(trimmed), 300);

    return () => clearTimeout(timer);
  }, [trimmed, q]);

  return { text, setText, q, settled: trimmed === q };
}

function buildSkillMarkdown(name: string, description: string, instructions: string) {
  const cleanName = name.trim();
  const cleanDesc = description.trim().replace(/\s+/g, " ");
  const body = instructions.trim();

  return `---\nname: ${cleanName}\ndescription: ${JSON.stringify(cleanDesc)}\n---\n\n${body || `# ${cleanName}\n`}\n`;
}

export function SkillsWorkbench({
  scope,
  heading,
  skills,
  levels,
  focusSearch = false,
  onInstallCatalog,
  extraActions,
  createOpen: controlledCreateOpen,
  onCreateOpenChange,
}: {
  scope: SkillsWorkbenchScope;
  heading?: Ref<HTMLHeadingElement>;
  skills?: Skill[];
  levels?: BotIntegrations["levels"];
  focusSearch?: boolean;
  onInstallCatalog?: (skill: SkillCatalogEntry) => void;
  extraActions?: ReactNode;
  createOpen?: boolean;
  onCreateOpenChange?: (open: boolean) => void;
}) {
  const botId = scope.kind === "bot" ? scope.botId : undefined;
  const search = useDebouncedSearch();
  const inputRef = useRef<HTMLInputElement>(null);
  const [scopeFilter, setScopeFilter] = useState<"all" | SkillScope | "attention">("all");
  const [selected, setSelected] = useState<{ name: string; scope: SkillScope }>();
  const [internalCreateOpen, setInternalCreateOpen] = useState(false);

  const createOpen = controlledCreateOpen ?? internalCreateOpen;
  const setCreateOpen = onCreateOpenChange ?? setInternalCreateOpen;

  useEffect(() => {
    if (focusSearch && inputRef.current) {
      inputRef.current.focus({ preventScroll: true });
      inputRef.current.scrollIntoView({ block: "center" });
    }
  }, [focusSearch]);

  const catalogQuery = useInfiniteQuery({
    queryKey: ["skillCatalog", search.q],
    enabled: scope.kind === "shared" && !!search.q && search.settled,
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }) => {
      const { data } = await searchSkillCatalog({
        query: { q: search.q, offset: pageParam },
        signal,
        throwOnError: true,
      });

      return data;
    },
    getNextPageParam: (page) => page.nextOffset,
  });

  const installed = useMemo(() => skills ?? [], [skills]);
  const terms = search.text.trim().toLowerCase();
  const erroredSkills = installed.filter((skill) => Boolean(skill.error));
  const botScoped = installed.filter((skill) => skill.scope === "agent");
  const sharedScoped = installed.filter((skill) => skill.scope === "dex");
  const projectScoped = installed.filter((skill) => skill.scope === "project");

  const visibleSkills = useMemo(() => {
    const bySearch = terms
      ? installed.filter(
          (skill) =>
            skill.name.toLowerCase().includes(terms) ||
            skill.description.toLowerCase().includes(terms) ||
            (skill.error ?? "").toLowerCase().includes(terms) ||
            skill.scope.toLowerCase().includes(terms),
        )
      : installed;

    const byFilter = bySearch.filter((skill) => {
      if (scopeFilter === "attention") return Boolean(skill.error);

      if (scopeFilter === "all") return true;

      return skill.scope === scopeFilter;
    });

    return [...byFilter].sort((a, b) => {
      const aErr = a.error ? 0 : 1;
      const bErr = b.error ? 0 : 1;

      return aErr - bErr || a.name.localeCompare(b.name);
    });
  }, [installed, terms, scopeFilter]);

  const catalogSkills = catalogQuery.data?.pages.flatMap((page) => page.skills) ?? [];

  return (
    <div className="space-y-5 pb-20 dex-touch:pb-[calc(5rem+env(safe-area-inset-bottom))]">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <div className="flex items-baseline gap-2">
          <h2
            ref={heading}
            tabIndex={-1}
            className="dex-section-label font-display text-lg font-semibold tracking-[-0.015em] text-foreground outline-none"
          >
            Skills
          </h2>
          {installed.length > 0 ? (
            <span className="text-xs tabular-nums text-muted-foreground">{installed.length}</span>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {extraActions}
          {!onCreateOpenChange ? (
            <Button
              size="sm"
              variant="outline"
              className="max-sm:min-h-11 pointer-coarse:min-h-11"
              onClick={() => setCreateOpen(true)}
            >
              <Plus aria-hidden /> New skill
            </Button>
          ) : null}
        </div>
      </div>

      <div className="flex flex-col gap-3">
        <div className="max-w-md">
          <WorkbenchSearch
            id="skill-catalog-search"
            label="Search skill catalog"
            placeholder={
              scope.kind === "shared"
                ? "Search installed skills or catalog…"
                : "Filter Bot skills by name or description…"
            }
            value={search.text}
            onChange={search.setText}
            inputRef={inputRef}
          />
        </div>

        {scope.kind === "bot" ? (
          <WorkbenchFilterPills
            label="Filter skills by scope"
            value={scopeFilter}
            onChange={setScopeFilter}
            options={[
              { id: "all", label: `All (${installed.length})` },
              { id: "agent", label: `Bot (${botScoped.length})` },
              { id: "dex", label: `Shared (${sharedScoped.length})` },
              { id: "project", label: `Project (${projectScoped.length})` },
              ...(erroredSkills.length
                ? [
                    {
                      id: "attention" as const,
                      label: `Needs attention (${erroredSkills.length})`,
                      tone: "attention" as const,
                    },
                  ]
                : []),
            ]}
          />
        ) : erroredSkills.length > 0 ? (
          <WorkbenchFilterPills
            label="Filter shared skills"
            value={scopeFilter}
            onChange={setScopeFilter}
            options={[
              { id: "all", label: `All (${installed.length})` },
              {
                id: "attention",
                label: `Needs attention (${erroredSkills.length})`,
                tone: "attention",
              },
            ]}
          />
        ) : null}
      </div>

      {erroredSkills.length > 0 && scopeFilter !== "attention" ? (
        <AttentionBanner
          tone="negative"
          label="Skills needing attention"
          title={
            erroredSkills.length === 1
              ? `${erroredSkills[0]!.name} has a SKILL.md error`
              : `${erroredSkills.length} skills have SKILL.md errors`
          }
          description="Invalid skills are skipped from Bot prompts. Open a skill below to inspect or fix SKILL.md."
          action={
            <Button
              size="xs"
              variant="secondary"
              className="max-sm:min-h-11 pointer-coarse:min-h-11"
              onClick={() => setScopeFilter("attention")}
            >
              Show errors
            </Button>
          }
        />
      ) : null}

      {visibleSkills.length > 0 ? (
        <Panel>
          <ul role="list" className="divide-y divide-border">
            {visibleSkills.map((skill) => (
              <li
                key={`${skill.scope}:${skill.name}`}
                className="flex flex-col gap-1 px-3 py-2 sm:px-4 [overflow-wrap:anywhere]"
              >
                <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
                  <Button
                    variant="ghost"
                    aria-label={`Inspect ${skill.name}`}
                    aria-haspopup="dialog"
                    className="h-auto min-h-12 w-full min-w-0 flex-1 justify-start gap-3 rounded-lg px-1 py-1.5 text-left whitespace-normal"
                    onClick={() => setSelected({ name: skill.name, scope: skill.scope })}
                  >
                    <span className={workbenchIconTile} aria-hidden>
                      <BookOpen className="size-4" />
                    </span>
                    <span className="flex min-w-0 flex-1 flex-col gap-1">
                      <span className="flex flex-wrap items-center gap-2">
                        <span className="font-mono text-sm font-medium text-foreground">{skill.name}</span>
                        <ScopeBadge scope={skill.scope} overrides={skill.overrides} />
                        {skill.error ? (
                          <StatusBadge status="failed" label="Invalid" tone="negative" size="sm" />
                        ) : null}
                      </span>
                      <span
                        className={cn(
                          "line-clamp-2 text-xs font-normal",
                          skill.error ? "text-red" : "text-muted-foreground",
                        )}
                      >
                        {skill.error ?? skill.description}
                      </span>
                    </span>
                    <ChevronRight className="size-4 shrink-0 text-muted-foreground" aria-hidden />
                  </Button>
                  {botId && skill.scope === "dex" ? (
                    <Link
                      to="/integrations"
                      search={{ section: "skills" }}
                      className="pl-12 text-xs text-muted-foreground underline hover:text-foreground sm:pl-0"
                    >
                      Manage in Integrations
                    </Link>
                  ) : null}
                </div>
              </li>
            ))}
          </ul>
        </Panel>
      ) : skills ? (
        <WorkbenchEmpty
          icon={<BookOpen className="size-4" />}
          title={
            terms
              ? "No matching installed skills"
              : scopeFilter !== "all"
                ? "No skills in this filter"
                : scope.kind === "shared"
                  ? "No shared skills yet."
                  : "No skills available to this Bot."
          }
          description={
            terms
              ? scope.kind === "shared"
                ? "Check the public Skill catalog results below, or create a new skill."
                : "Try another name or clear your filter."
              : scope.kind === "shared"
                ? "Create a shared skill directly, or search the Skill catalog above to review and install from GitHub."
                : "Create a Bot-specific skill or install one from the Skill catalog."
          }
          action={
            terms || scopeFilter !== "all" ? (
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  search.setText("");
                  setScopeFilter("all");
                }}
              >
                Clear filters
              </Button>
            ) : undefined
          }
        />
      ) : null}

      {scope.kind === "bot" && levels?.length ? (
        <details className="rounded-xl border border-border bg-muted/30 px-4 py-3 text-xs text-muted-foreground">
          <summary className="cursor-pointer font-medium text-foreground">
            Skill precedence &amp; file levels
          </summary>
          <p className="mt-2">
            Narrower levels override wider levels with the same skill name (Shared → Bot → Project).
          </p>
          <ul className="mt-2 space-y-1.5 [overflow-wrap:anywhere]">
            {levels.map((level) => (
              <li key={level.scope} className="flex flex-wrap items-center gap-2">
                <ScopeBadge scope={level.scope === "agent" ? "agent" : "dex"} />
                <Mono>{level.dir}/skills/</Mono>
              </li>
            ))}
          </ul>
        </details>
      ) : null}

      {scope.kind === "shared" && search.settled && search.q ? (
        <section className="space-y-3 border-t border-border pt-5" aria-label="Skill catalog results">
          <div className="flex items-baseline justify-between gap-2">
            <h3 className="dex-section-label font-display text-base font-semibold text-foreground">
              Skill catalog
            </h3>
            <span className="text-xs text-muted-foreground">
              Preview SKILL.md and review via Bot before import
            </span>
          </div>
          {catalogQuery.isPending ? (
            <p role="status" className="text-xs text-muted-foreground">
              Searching…
            </p>
          ) : null}
          {catalogQuery.error ? (
            <Failure
              title="Could not search the catalog"
              error={catalogQuery.error}
              retry={() => {
                if (catalogQuery.isFetchNextPageError) void catalogQuery.fetchNextPage();
                else void catalogQuery.refetch();
              }}
            />
          ) : null}
          {!catalogQuery.isPending && !catalogQuery.error && catalogSkills.length === 0 ? (
            <p className="text-xs text-muted-foreground">No matching skills in catalog.</p>
          ) : null}
          {catalogSkills.length > 0 ? (
            <Panel>
              <ul role="list" className="divide-y divide-border">
                {catalogSkills.map((skill) => {
                  const source = skillSource(skill.sourceUrl);

                  return (
                    <li
                      key={skill.id}
                      className="flex flex-col gap-3 px-4 py-3.5 sm:flex-row sm:items-start [overflow-wrap:anywhere]"
                    >
                      <span className={workbenchIconTile} aria-hidden>
                        <BookOpen className="size-4" />
                      </span>
                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                          <h4 className="text-sm font-medium text-foreground">{skill.name}</h4>
                          {skill.author ? (
                            <span className="text-xs text-muted-foreground">by {skill.author}</span>
                          ) : null}
                          {skill.stars && skill.stars > 0 ? (
                            <span className="text-xs tabular-nums text-muted-foreground">
                              {skill.stars} stars
                            </span>
                          ) : null}
                        </div>
                        <p className="text-xs text-muted-foreground">{skill.description}</p>
                        {source ? (
                          <a
                            href={source}
                            target="_blank"
                            rel="noreferrer"
                            className="inline-flex items-center gap-1 text-xs text-muted-foreground underline hover:text-foreground"
                          >
                            {skill.author ? `Source by ${skill.author}` : "View source"}
                            <ExternalLink className="size-3" aria-hidden />
                          </a>
                        ) : (
                          <p className="text-xs text-muted-foreground">No supported source link.</p>
                        )}
                      </div>
                      {source && onInstallCatalog ? (
                        <Button
                          size="sm"
                          variant="outline"
                          aria-label={`Install ${skill.name}`}
                          className="shrink-0 max-sm:min-h-11 pointer-coarse:min-h-11"
                          onClick={() => onInstallCatalog(skill)}
                        >
                          Install
                        </Button>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            </Panel>
          ) : null}
          {catalogQuery.hasNextPage && !catalogQuery.isFetchNextPageError ? (
            <Button
              size="sm"
              variant="outline"
              disabled={catalogQuery.isFetchingNextPage}
              onClick={() => void catalogQuery.fetchNextPage()}
            >
              {catalogQuery.isFetchingNextPage ? "Loading…" : "Load more skills"}
            </Button>
          ) : null}
        </section>
      ) : null}

      {selected ? (
        <SkillDetailDrawer
          scope={scope}
          skillName={selected.name}
          skillScope={selected.scope}
          onClose={() => setSelected(undefined)}
        />
      ) : null}

      {createOpen ? (
        <CreateSkillDialog
          scope={scope}
          onClose={() => setCreateOpen(false)}
          onCreated={(createdName) => {
            setCreateOpen(false);
            setSelected({ name: createdName, scope: botId ? "agent" : "dex" });
          }}
        />
      ) : null}
    </div>
  );
}

function SkillDetailDrawer({
  scope,
  skillName,
  skillScope,
  onClose,
}: {
  scope: SkillsWorkbenchScope;
  skillName: string;
  skillScope: SkillScope;
  onClose: () => void;
}) {
  const botId = scope.kind === "bot" ? scope.botId : undefined;
  const queryClient = useQueryClient();
  const { notify } = useApp();
  const [activeFile, setActiveFile] = useState("SKILL.md");
  const [viewMode, setViewMode] = useState<"rendered" | "source">("rendered");
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState<string>();
  const [confirmDelete, setConfirmDelete] = useState(false);

  const detailQuery = useQuery({
    queryKey: botId
      ? getBotSkillQueryKey({
          path: { botId, name: skillName },
          query: { scope: skillScope, file: activeFile },
        })
      : getSharedSkillQueryKey({ path: { name: skillName }, query: { file: activeFile } }),
    queryFn: async ({ signal }) => {
      const { data } = botId
        ? await getBotSkill({
            path: { botId, name: skillName },
            query: { scope: skillScope, file: activeFile },
            signal,
            throwOnError: true,
          })
        : await getSharedSkill({
            path: { name: skillName },
            query: { file: activeFile },
            signal,
            throwOnError: true,
          });

      return data;
    },
  });

  const detail = detailQuery.data;
  const editorContent = draft ?? (detail?.activeFile === "SKILL.md" ? detail.content : undefined);

  const invalidate = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: getSharedIntegrationsQueryKey() }),
      queryClient.invalidateQueries({ queryKey: getSharedSkillQueryKey({ path: { name: skillName } }) }),
      botId
        ? queryClient.invalidateQueries({ queryKey: getBotIntegrationsQueryKey({ path: { botId } }) })
        : queryClient.invalidateQueries({ queryKey: [{ _id: "getBotIntegrations" }] }),
      botId
        ? queryClient.invalidateQueries({
            queryKey: getBotSkillQueryKey({ path: { botId, name: skillName } }),
          })
        : Promise.resolve(),
    ]);
  };

  const save = useMutation({
    mutationFn: async (content: string) => {
      if (botId) {
        const { data } = await updateBotSkill({
          path: { botId, name: skillName },
          body: { content },
          throwOnError: true,
        });

        return data;
      }

      const { data } = await updateSharedSkill({
        path: { name: skillName },
        body: { content },
        throwOnError: true,
      });

      return data;
    },
    onSuccess: async (updated) => {
      await invalidate();
      setDraft(undefined);
      setEditing(false);
      notify(`Saved ${updated.name}.`);

      if (updated.name !== skillName) onClose();
    },
  });

  const remove = useMutation({
    mutationFn: async () => {
      if (botId) {
        await deleteBotSkill({ path: { botId, name: skillName }, throwOnError: true });
      } else {
        await deleteSharedSkill({ path: { name: skillName }, throwOnError: true });
      }
    },
    onSuccess: async () => {
      await invalidate();
      notify(
        botId && detail?.overrides
          ? `Removed Bot override for ${skillName}. Shared skill restored.`
          : `Deleted skill ${skillName}.`,
      );
      setConfirmDelete(false);
      onClose();
    },
  });

  const isMarkdown = (detail?.activeFile ?? activeFile).toLowerCase().endsWith(".md");

  const renderedMarkdown = useMemo(() => {
    if (!detail) return "";

    return detail.activeFile === "SKILL.md" ? stripSkillFrontmatter(detail.content) : detail.content;
  }, [detail]);

  const busy = save.isPending || remove.isPending;

  return (
    <>
      <SettingsDrawer
        title={detail?.name ?? skillName}
        description={
          detail?.scope === "dex"
            ? botId
              ? "Inherited from shared Integrations. Edit or remove it on the global Skills tab."
              : "Shared skill available to all Bots unless a Bot or project overrides it."
            : detail?.scope === "agent"
              ? detail.overrides
                ? "Bot-level skill overriding a shared skill with the same name."
                : "Bot-specific managed skill."
              : "Project skill read from the Bot workspace (read-only here)."
        }
        pending={busy}
        onClose={() => {
          setDraft(undefined);
          setEditing(false);
          onClose();
        }}
        footer={
          editing ? (
            <>
              <Button
                variant="secondary"
                size="sm"
                disabled={save.isPending}
                onClick={() => {
                  setDraft(undefined);
                  setEditing(false);
                }}
              >
                Cancel
              </Button>
              <Button
                size="sm"
                disabled={save.isPending || !editorContent?.trim()}
                onClick={() => {
                  if (editorContent !== undefined) save.mutate(editorContent);
                }}
              >
                {save.isPending ? (
                  <>
                    <Spinner /> Saving…
                  </>
                ) : (
                  "Save SKILL.md"
                )}
              </Button>
            </>
          ) : (
            <div className="flex w-full flex-wrap items-center justify-between gap-2">
              {detail?.editable ? (
                <Button
                  variant="ghost"
                  size="sm"
                  className="text-red hover:bg-red-tint hover:text-red"
                  disabled={busy}
                  onClick={() => {
                    remove.reset();
                    setConfirmDelete(true);
                  }}
                >
                  <Trash2 className="size-3.5" aria-hidden />
                  {detail.overrides ? "Remove Bot override" : "Delete skill"}
                </Button>
              ) : botId && detail?.scope === "dex" ? (
                <Link
                  to="/integrations"
                  search={{ section: "skills" }}
                  className="inline-flex items-center gap-1 text-xs text-muted-foreground underline hover:text-foreground"
                >
                  Manage in Integrations <ExternalLink className="size-3" aria-hidden />
                </Link>
              ) : (
                <span className="text-xs text-muted-foreground">Read-only workspace skill</span>
              )}
              <div className="flex items-center gap-2">
                {detail?.editable ? (
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={busy}
                    onClick={() => {
                      setActiveFile("SKILL.md");
                      setDraft(undefined);
                      save.reset();
                      setEditing(true);
                    }}
                  >
                    <Pencil className="size-3.5" aria-hidden /> Edit SKILL.md
                  </Button>
                ) : null}
                <Button variant="secondary" size="sm" disabled={busy} onClick={onClose}>
                  Done
                </Button>
              </div>
            </div>
          )
        }
      >
        {detailQuery.isPending ? (
          <Loading rows={3} />
        ) : detailQuery.isError ? (
          <Failure
            title="Could not load skill"
            error={detailQuery.error}
            retry={() => void detailQuery.refetch()}
          />
        ) : detail ? (
          <div className="space-y-4">
            <div className="flex flex-wrap items-center gap-2">
              <ScopeBadge scope={detail.scope} overrides={detail.overrides} />
              <Mono>{detail.dirName}</Mono>
              {detail.error ? (
                <StatusBadge status="failed" label="Invalid" tone="negative" size="sm" />
              ) : null}
            </div>

            {detail.error ? <Failure title="SKILL.md validation error" error={detail.error} /> : null}

            {detail.description ? (
              <p className="text-sm leading-relaxed text-foreground">{detail.description}</p>
            ) : null}

            <div className="space-y-1">
              <span className="text-xs font-medium text-muted-foreground">Path</span>
              <div>
                <CopyChip value={detail.path} ariaLabel="Skill path" />
              </div>
            </div>

            {editing ? (
              editorContent === undefined ? (
                <Loading rows={3} />
              ) : (
                <div className="space-y-3">
                  <Field
                    label="SKILL.md"
                    hint="Must start with YAML front matter containing a description (1–1024 characters)."
                  >
                    {({ id, describedBy }) => (
                      <Textarea
                        id={id}
                        aria-describedby={describedBy}
                        rows={16}
                        className="font-mono text-xs"
                        value={editorContent}
                        disabled={save.isPending}
                        onChange={(event) => setDraft(event.target.value)}
                      />
                    )}
                  </Field>
                  {save.isError ? <Failure title="Could not save SKILL.md" error={save.error} /> : null}
                </div>
              )
            ) : (
              <>
                {detail.files.length > 1 ? (
                  <div className="space-y-1.5">
                    <span className="text-xs font-medium text-muted-foreground">
                      Files ({detail.files.length})
                    </span>
                    <div role="group" aria-label="Skill files" className="flex flex-wrap gap-1.5">
                      {detail.files.map((file) => (
                        <button
                          key={file}
                          type="button"
                          aria-pressed={detail.activeFile === file}
                          onClick={() => setActiveFile(file)}
                          className="inline-flex min-h-8 items-center gap-1 rounded-md border border-border bg-card px-2.5 font-mono text-xs text-muted-foreground transition-colors hover:text-foreground aria-pressed:border-transparent aria-pressed:bg-muted aria-pressed:font-medium aria-pressed:text-foreground"
                        >
                          {file.endsWith(".md") ? (
                            <FileText className="size-3" aria-hidden />
                          ) : (
                            <FileCode2 className="size-3" aria-hidden />
                          )}
                          <span>{file}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                ) : null}

                <div className="overflow-hidden rounded-xl border border-border bg-card">
                  <div className="flex items-center justify-between gap-2 border-b border-border bg-muted/30 px-3.5 py-2">
                    <span className="font-mono text-xs font-medium text-foreground">{detail.activeFile}</span>
                    {isMarkdown ? (
                      <div role="group" aria-label="View mode" className="flex items-center gap-1">
                        <Button
                          type="button"
                          size="xs"
                          variant={viewMode === "rendered" ? "secondary" : "ghost"}
                          onClick={() => setViewMode("rendered")}
                        >
                          Preview
                        </Button>
                        <Button
                          type="button"
                          size="xs"
                          variant={viewMode === "source" ? "secondary" : "ghost"}
                          onClick={() => setViewMode("source")}
                        >
                          Source
                        </Button>
                      </div>
                    ) : null}
                  </div>
                  <div className="max-h-96 overflow-y-auto px-4 py-3">
                    {isMarkdown && viewMode === "rendered" ? (
                      renderedMarkdown ? (
                        <MarkdownBody content={renderedMarkdown} />
                      ) : (
                        <p className="text-xs text-muted-foreground">No instructions below front matter.</p>
                      )
                    ) : (
                      <pre className="overflow-x-auto font-mono text-xs leading-relaxed text-foreground whitespace-pre-wrap">
                        {detail.content}
                      </pre>
                    )}
                  </div>
                </div>
                {detail.truncated ? <Note>Showing the first 256 KiB of this file.</Note> : null}
              </>
            )}
          </div>
        ) : null}
      </SettingsDrawer>

      {confirmDelete && detail ? (
        <Confirm
          title={detail.overrides ? `Remove Bot override ${detail.name}` : `Delete ${detail.name}`}
          description={
            detail.overrides
              ? "Deletes this Bot's copy of the skill so the shared skill becomes active again."
              : "Deletes this skill directory and all files inside it from the managed store."
          }
          confirmLabel={detail.overrides ? "Remove override" : "Delete skill"}
          pending={remove.isPending}
          error={remove.error}
          onCancel={() => setConfirmDelete(false)}
          onConfirm={() => remove.mutate()}
        />
      ) : null}
    </>
  );
}

function CreateSkillDialog({
  scope,
  onClose,
  onCreated,
}: {
  scope: SkillsWorkbenchScope;
  onClose: () => void;
  onCreated: (name: string) => void;
}) {
  const botId = scope.kind === "bot" ? scope.botId : undefined;
  const queryClient = useQueryClient();
  const { notify } = useApp();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [instructions, setInstructions] = useState("");
  const [rawMode, setRawMode] = useState(false);
  const [rawContent, setRawContent] = useState("");

  const create = useMutation({
    mutationFn: async () => {
      const content = rawMode ? rawContent : buildSkillMarkdown(name, description, instructions);

      if (botId) {
        const { data } = await createBotSkill({
          path: { botId },
          body: { name: name.trim(), content },
          throwOnError: true,
        });

        return data;
      }

      const { data } = await createSharedSkill({
        body: { name: name.trim(), content },
        throwOnError: true,
      });

      return data;
    },
    onSuccess: async (created) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: getSharedIntegrationsQueryKey() }),
        botId
          ? queryClient.invalidateQueries({ queryKey: getBotIntegrationsQueryKey({ path: { botId } }) })
          : queryClient.invalidateQueries({ queryKey: [{ _id: "getBotIntegrations" }] }),
      ]);
      notify(`Created skill ${created.name}.`);
      onCreated(created.name);
    },
  });

  const cleanName = name.trim();

  const nameError =
    cleanName && !validSkillDirectory(cleanName) ? "Use letters, digits, -, _, or ." : undefined;

  const canSubmit =
    !create.isPending &&
    Boolean(cleanName) &&
    !nameError &&
    (rawMode ? Boolean(rawContent.trim()) : Boolean(description.trim()));

  return (
    <AdaptiveOverlay
      title={botId ? "New Bot skill" : "New shared skill"}
      description={
        botId
          ? "Saved in this Bot's managed skill store. Overrides any shared skill with the same name."
          : "Saved in the shared skill store so all Bots can load it."
      }
      pending={create.isPending}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" disabled={create.isPending} onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="create-skill-form" disabled={!canSubmit}>
            {create.isPending ? (
              <>
                <Spinner /> Creating…
              </>
            ) : (
              "Create skill"
            )}
          </Button>
        </>
      }
    >
      <form
        id="create-skill-form"
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();

          if (canSubmit) create.mutate();
        }}
      >
        <Field label="Skill name" hint="Directory name (letters, digits, -, _, .)." error={nameError}>
          {({ id, describedBy, invalid }) => (
            <Input
              id={id}
              aria-describedby={describedBy}
              aria-invalid={invalid || undefined}
              value={name}
              maxLength={64}
              disabled={create.isPending}
              placeholder="release-checklist"
              autoComplete="off"
              required
              autoFocus
              onChange={(event) => setName(event.target.value)}
            />
          )}
        </Field>

        <div className="flex items-center justify-between gap-2">
          <span className="text-xs font-medium text-muted-foreground">Authoring mode</span>
          <div role="group" aria-label="Skill editor mode" className="flex items-center gap-1">
            <Button
              type="button"
              size="xs"
              variant={!rawMode ? "secondary" : "ghost"}
              onClick={() => setRawMode(false)}
            >
              Guided
            </Button>
            <Button
              type="button"
              size="xs"
              variant={rawMode ? "secondary" : "ghost"}
              onClick={() => {
                if (
                  !rawMode &&
                  !rawContent.trim() &&
                  (name.trim() || description.trim() || instructions.trim())
                ) {
                  setRawContent(buildSkillMarkdown(name || "my-skill", description, instructions));
                }

                setRawMode(true);
              }}
            >
              Raw SKILL.md
            </Button>
          </div>
        </div>

        {rawMode ? (
          <Field
            label="SKILL.md content"
            hint="Must begin with YAML front matter containing a description (1–1024 characters)."
          >
            {({ id, describedBy }) => (
              <Textarea
                id={id}
                aria-describedby={describedBy}
                rows={10}
                className="font-mono text-xs"
                value={rawContent}
                disabled={create.isPending}
                onChange={(event) => setRawContent(event.target.value)}
                required
              />
            )}
          </Field>
        ) : (
          <>
            <Field label="Description" hint="Shown in Bot prompts so the Bot knows when to read this skill.">
              {({ id, describedBy }) => (
                <Input
                  id={id}
                  aria-describedby={describedBy}
                  value={description}
                  maxLength={1024}
                  disabled={create.isPending}
                  placeholder="When preparing a release, run tests, verify tags, and draft notes."
                  required
                  onChange={(event) => setDescription(event.target.value)}
                />
              )}
            </Field>
            <Field label="Instructions (Markdown)" hint="Steps, commands, and constraints for the Bot.">
              {({ id, describedBy }) => (
                <Textarea
                  id={id}
                  aria-describedby={describedBy}
                  rows={8}
                  value={instructions}
                  disabled={create.isPending}
                  placeholder="# Release checklist\n\n1. Run full checks..."
                  onChange={(event) => setInstructions(event.target.value)}
                />
              )}
            </Field>
          </>
        )}

        {create.isError ? <Failure title="Could not create skill" error={errorText(create.error)} /> : null}
      </form>
    </AdaptiveOverlay>
  );
}
