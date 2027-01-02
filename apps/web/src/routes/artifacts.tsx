import { projectBot } from "../lib/bot-scope";
import { ProjectSelect } from "../components/project-nav";
import { useEffect, useRef, useState, useSyncExternalStore, type RefObject } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { linkOptions, Link, useNavigate } from "@tanstack/react-router";
import {
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ExternalLink,
  Eye,
  FolderSearch,
  MessageSquarePlus,
  PanelLeft,
  Pencil,
  RotateCcw,
  Trash2,
  X,
} from "lucide-react";
import type { Artifact, ArtifactVersion } from "../api/generated/types.gen";
import { deleteArtifact, getMainSession, getSession, renameArtifact } from "../api/generated/sdk.gen";
import {
  listArtifactsOptions,
  listArtifactVersionsOptions,
  listBotsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { artifactPreviewKind } from "../lib/artifact-preview";
import { useHostFeatures, isNativeWorkspace, postNativeHost, useNativeBackOverlay } from "../lib/native-host";
import { putSessionDraft } from "../lib/session-draft";
import { useListKeyboard } from "../lib/use-list-keyboard";
import { sessionTime } from "../lib/sessions";
import { cn } from "../lib/utils";
import {
  ArtifactIcon,
  artifactHtmlPattern,
  artifactImagePattern,
  artifactMarkdownPattern,
  artifactTextPattern,
  artifactUiSpecPattern,
} from "../components/artifact-icon";
import {
  ArtifactButton,
  ArtifactDownload,
  ArtifactMenu,
  ArtifactToolbar,
  HtmlArtifactFrame,
} from "../components/artifact-preview";
import { Confirm } from "../components/confirm";
import { Modal } from "../components/dialog";
import { Failure, Loading } from "../components/feedback";
import { Select } from "../components/form";
import { Empty, MainPane } from "../components/page";
import { GenUIView } from "../components/bot/genui-view";
import { Markdown } from "../components/bot/transcript";
import { getWorkspaceInfo } from "../components/workspace-settings";
import { Button, buttonVariants } from "../components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "../components/ui/dropdown-menu";
import { Input } from "../components/ui/input";
import { Label } from "../components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";

const typeFilters = ["All", "HTML", "Markdown", "Images", "Code", "Files"] as const;

type TypeFilter = (typeof typeFilters)[number];

type ArtifactTarget = Pick<Artifact, "id" | "name">;

function fileType(fileName: string): Exclude<TypeFilter, "All"> {
  if (artifactHtmlPattern.test(fileName)) return "HTML";

  if (artifactMarkdownPattern.test(fileName)) return "Markdown";

  if (artifactImagePattern.test(fileName)) return "Images";

  if (artifactTextPattern.test(fileName) || artifactUiSpecPattern.test(fileName)) return "Code";

  return "Files";
}

function sizeLabel(bytes: number) {
  return bytes < 1024 ? `${bytes} B` : `${(bytes / 1024).toFixed(1)} KiB`;
}

const wide = () => matchMedia("(min-width: 40rem)");

function subscribeWidth(change: () => void) {
  const media = wide();
  media.addEventListener("change", change);

  return () => media.removeEventListener("change", change);
}

function sourceChat(botId: string, session: number) {
  return session > 0
    ? linkOptions({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(session) } })
    : linkOptions({ to: "/b/$botId", params: { botId } });
}

function SourceLink({ bot, session, className }: { bot: string; session: number; className?: string }) {
  return (
    <Link
      {...sourceChat(bot, session)}
      className={cn(
        buttonVariants({ size: "icon-sm", variant: "ghost" }),
        "size-11 shrink-0 sm:size-8",
        className,
      )}
      aria-label="Go to source chat"
      title="Go to source chat"
    >
      <ExternalLink aria-hidden />
    </Link>
  );
}

function ArtifactRetry({ onClick }: { onClick: () => void }) {
  return (
    <ArtifactButton variant="secondary" label="Try again" onClick={onClick}>
      <RotateCcw aria-hidden />
    </ArtifactButton>
  );
}

export function ArtifactsPage({
  artifactId,
  versionNumber,
  sessionId,
  project,
  onProjectChange,
  botFilter,
  onSelectArtifact,
  onSelectVersion,
  onBotFilterChange,
}: {
  artifactId?: string;
  versionNumber?: number;
  sessionId?: number;
  project?: string;
  onProjectChange?: (project?: string) => void;
  botFilter?: string;
  onSelectArtifact: (id?: string) => void;
  onSelectVersion: (version?: number) => void;
  onBotFilterChange: (bot?: string) => void;
}) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const desktop = useSyncExternalStore(
    subscribeWidth,
    () => wide().matches,
    () => true,
  );

  const [listOpen, setListOpen] = useState(true);
  const [previewDismissed, setPreviewDismissed] = useState(false);
  const searchRef = useRef<HTMLInputElement>(null);
  const returnToRow = useRef<HTMLElement | null>(null);
  const [search, setSearch] = useState("");
  const [typeFilter, setTypeFilter] = useState<TypeFilter>("All");
  const [versionsOpen, setVersionsOpen] = useState(false);
  const [editing, setEditing] = useState<ArtifactTarget>();
  const [name, setName] = useState("");
  const [confirm, setConfirm] = useState<ArtifactTarget>();

  const list = useQuery({
    ...listArtifactsOptions({ query: { projectId: project, botId: botFilter } }),
    staleTime: 0,
  });

  const botsQuery = useQuery(listBotsOptions());
  const bots = (botsQuery.data?.bots ?? []).map((b) => projectBot(b));
  const isActiveBot = (id: string) => bots.some((bot) => bot.id === id);

  const botName = (id: string) =>
    bots.find((bot) => bot.id === id)?.name ?? (botsQuery.isSuccess ? "Deleted Bot" : id);

  const all = list.data?.artifacts ?? [];
  const term = search.trim().toLowerCase();

  const matching = all.filter((item) =>
    [item.name, item.fileName, botName(item.botId), String(item.sessionId)].some((field) =>
      field.toLowerCase().includes(term),
    ),
  );

  const artifacts = matching.filter((item) => typeFilter === "All" || fileType(item.fileName) === typeFilter);
  // Explicit deep links can name older versions from a different Bot than the list row.
  const explicit = artifactId ? all.find((item) => item.id === artifactId) : undefined;
  const selected = artifactId ? explicit : desktop && !previewDismissed ? artifacts[0] : undefined;
  // A Task can cite a deliverable outside the source Project. Keep the list scoped.
  const historyId = project && artifactId && !botFilter ? artifactId : selected?.id;
  const mobileDetailOpen = !desktop && Boolean(artifactId);

  function reset() {
    setSearch("");
    setTypeFilter("All");

    if (botFilter) onBotFilterChange(undefined);
  }

  // Browser Back already restores the previous URL. Replacing it here would overwrite the source Chat.
  useNativeBackOverlay(mobileDetailOpen && isNativeWorkspace(), () => onSelectArtifact(undefined));
  useNativeBackOverlay(versionsOpen, () => setVersionsOpen(false));

  const history = useQuery({
    ...listArtifactVersionsOptions({ path: { artifactId: historyId ?? "" } }),
    enabled: Boolean(historyId),
    staleTime: 0,
  });

  const active = selected ?? history.data?.artifact;
  const versions = [...(history.data?.versions ?? [])].reverse();

  const current = history.isError
    ? undefined
    : versionNumber
      ? versions.find((entry) => entry.version === versionNumber)
      : ((artifactId && sessionId ? versions.find((entry) => entry.sessionId === sessionId) : undefined) ??
        versions[0]);

  const fileName = current?.fileName ?? active?.fileName ?? "";
  const { revealArtifact } = useHostFeatures();

  const refresh = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: [{ _id: "listArtifacts" }] }),
      queryClient.invalidateQueries({ queryKey: [{ _id: "listArtifactVersions" }] }),
    ]);
  };

  const rename = useMutation({
    mutationFn: ({ id, to }: { id: string; to: string }) =>
      renameArtifact({ path: { artifactId: id }, body: { name: to }, throwOnError: true }),
    onSuccess: async () => {
      setEditing(undefined);
      await refresh();
    },
    onError: () => void refresh(),
  });

  const remove = useMutation({
    mutationFn: (id: string) => deleteArtifact({ path: { artifactId: id }, throwOnError: true }),
    onSuccess: async () => {
      setConfirm(undefined);
      onSelectArtifact(undefined);
      await refresh();
    },
    onError: () => void refresh(),
  });

  const continuation = useMutation({
    mutationFn: async ({ item, entry }: { item: Artifact; entry: ArtifactVersion }) => {
      const botId = entry.botId;

      const source =
        entry.sessionId > 0 ? await getSession({ path: { botId, sessionId: entry.sessionId } }) : undefined;

      if (source && !source.data && source.response?.status !== 404)
        throw new Error("Could not load the source session");
      const target = source?.data ?? (await getMainSession({ path: { botId }, throwOnError: true })).data;

      putSessionDraft(
        botId,
        target.id,
        `Continue editing the artifact ${item.name} (ID ${item.id}, version ${entry.version}). Copy it into your working directory with artifact_get, edit the copy, and publish it with artifact_publish and artifactId ${item.id}.`,
      );

      await navigate(sourceChat(botId, target.main ? 0 : target.id));
    },
  });

  const listRef: RefObject<HTMLDivElement | null> = useListKeyboard({
    search: searchRef,
    onMove: desktop ? (row) => row.click() : undefined,
    onEscape: () => {
      if (!active && !artifactId) return false;

      if (mobileDetailOpen) {
        returnToRow.current =
          listRef.current?.querySelector<HTMLElement>('[data-list-row][aria-current="true"]') ?? null;
      }

      setListOpen(true);

      if (desktop) setPreviewDismissed(true);
      selectItem();

      return true;
    },
  });

  useEffect(() => {
    if (mobileDetailOpen) return;

    returnToRow.current?.focus();
    returnToRow.current = null;
  }, [mobileDetailOpen]);

  function selectItem(id?: string) {
    if (id) setPreviewDismissed(false);

    setVersionsOpen(false);
    continuation.reset();
    onSelectArtifact(id);
  }

  const listControl = desktop ? (
    <ArtifactButton
      label={listOpen ? "Hide artifact list" : "Show artifact list"}
      onClick={() => setListOpen(!listOpen)}
    >
      <PanelLeft aria-hidden />
    </ArtifactButton>
  ) : (
    <ArtifactButton label="All artifacts" onClick={() => selectItem()}>
      <ChevronLeft aria-hidden />
    </ArtifactButton>
  );

  const leading = active ? (
    <div className="flex min-w-0 flex-1 items-center gap-0.5 sm:gap-1.5">
      {listControl}
      <h1 id="page-title" title={active.name} className="min-w-0 truncate text-sm font-semibold">
        {active.name}
      </h1>
      {current ? (
        <Popover open={versionsOpen} onOpenChange={setVersionsOpen}>
          <PopoverTrigger
            render={
              <Button
                size="xs"
                variant="secondary"
                aria-label={`Version ${current.version} of ${versions.length}`}
                className="h-11 min-w-11 shrink-0 gap-0.5 px-1.5 font-mono text-xs tabular-nums sm:h-7 sm:min-w-0"
              />
            }
          >
            v{current.version}
            <ChevronDown aria-hidden />
          </PopoverTrigger>
          <PopoverContent align="start" className="w-80 max-w-[85vw] p-1.5">
            <div className="px-2 py-1.5 text-xs font-semibold">Version history</div>
            <ul className="flex max-h-64 flex-col gap-0.5 overflow-y-auto" aria-label="Version history">
              {versions.map((entry) => (
                <li
                  key={entry.version}
                  className={cn(
                    "flex items-center gap-2 rounded-md px-2 text-xs",
                    current.version === entry.version ? "bg-secondary" : "hover:bg-accent",
                  )}
                >
                  <button
                    type="button"
                    aria-pressed={current.version === entry.version}
                    aria-label={`Version ${entry.version}`}
                    className="flex min-h-11 min-w-0 flex-1 items-center gap-2 text-left sm:min-h-8"
                    onClick={() => {
                      onSelectVersion(entry.version);
                      setVersionsOpen(false);
                    }}
                  >
                    <span className="shrink-0 font-mono font-medium">v{entry.version}</span>
                    <span className="min-w-0 truncate text-muted-foreground">
                      {sessionTime(Date.parse(entry.createdAt))} · {sizeLabel(entry.size)} ·{" "}
                      {botName(entry.botId)}
                    </span>
                  </button>
                  {isActiveBot(entry.botId) ? (
                    <SourceLink bot={entry.botId} session={entry.sessionId} />
                  ) : null}
                </li>
              ))}
            </ul>
          </PopoverContent>
        </Popover>
      ) : null}
      {current && isActiveBot(current.botId) ? (
        <SourceLink bot={current.botId} session={current.sessionId} className="hidden xl:inline-flex" />
      ) : null}
    </div>
  ) : (
    listControl
  );

  const artifactMenu =
    active && current ? (
      <>
        {isActiveBot(current.botId) ? (
          <>
            <DropdownMenuItem onClick={() => void navigate(sourceChat(current.botId, current.sessionId))}>
              <ExternalLink aria-hidden />
              Go to source chat
            </DropdownMenuItem>
            <DropdownMenuItem
              disabled={continuation.isPending}
              onClick={() => continuation.mutate({ item: active, entry: current })}
            >
              <MessageSquarePlus aria-hidden />
              Continue editing
            </DropdownMenuItem>
          </>
        ) : null}
        {revealArtifact ? (
          <DropdownMenuItem
            onClick={() =>
              postNativeHost({ op: "quickLookArtifact", artifactId: active.id, version: current.version })
            }
          >
            <Eye aria-hidden />
            Quick Look
          </DropdownMenuItem>
        ) : null}
        <DropdownMenuItem
          disabled={!revealArtifact}
          onClick={() =>
            revealArtifact &&
            postNativeHost({ op: "revealArtifact", artifactId: active.id, version: current.version })
          }
        >
          <FolderSearch aria-hidden />
          <span>
            Reveal in Finder
            {!revealArtifact ? (
              <span className="block text-xs font-normal">Requires a local workspace in the Mac app.</span>
            ) : null}
          </span>
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          onClick={() => {
            rename.reset();
            setName(active.name);
            setEditing({ id: active.id, name: active.name });
          }}
        >
          <Pencil aria-hidden />
          Rename
        </DropdownMenuItem>
        <DropdownMenuItem
          variant="destructive"
          onClick={() => {
            remove.reset();
            setConfirm({ id: active.id, name: active.name });
          }}
        >
          <Trash2 aria-hidden />
          Delete
        </DropdownMenuItem>
      </>
    ) : null;

  const download = current ? <ArtifactDownload url={current.url} name={fileName} /> : null;

  return (
    <MainPane headerTitle="Artifacts">
      <div ref={listRef} className="flex h-full min-h-0">
        <aside
          aria-label="Artifacts"
          className={cn(
            "min-h-0 min-w-0 flex-1 flex-col bg-sidebar/30 sm:w-64 sm:flex-none sm:border-r sm:border-border lg:w-72",
            (desktop ? listOpen : !mobileDetailOpen) ? "flex" : "hidden",
          )}
        >
          <div className="space-y-2 border-b border-border p-3">
            {onProjectChange ? <ProjectSelect filter value={project} onChange={onProjectChange} /> : null}
            <Input
              ref={searchRef}
              type="search"
              aria-label="Search artifacts"
              placeholder="Search artifacts…"
              className="h-11 sm:h-8"
              value={search}
              onChange={(event) => setSearch(event.target.value)}
            />
            <div className="flex gap-2">
              {bots.length > 1 || botFilter ? (
                <Select
                  aria-label="Filter by bot"
                  className="h-11 min-w-0 flex-1 truncate text-xs focus-visible:ring-2 focus-visible:ring-ring sm:h-8"
                  value={botFilter ?? ""}
                  onChange={(event) => onBotFilterChange(event.currentTarget.value || undefined)}
                >
                  <option value="">All bots</option>
                  {bots.map((bot) => (
                    <option key={bot.id} value={bot.id}>
                      {bot.name}
                    </option>
                  ))}
                </Select>
              ) : null}
              <Select
                aria-label="Filter by type"
                className="h-11 min-w-0 flex-1 text-xs focus-visible:ring-2 focus-visible:ring-ring sm:h-8"
                value={typeFilter}
                onChange={(event) => {
                  const type = typeFilters.find((entry) => entry === event.currentTarget.value);

                  if (type) setTypeFilter(type);
                }}
              >
                {typeFilters.map((type) => (
                  <option key={type} value={type}>
                    {type === "All" ? "All types" : type}
                  </option>
                ))}
              </Select>
            </div>
            <div className="flex min-h-6 items-center justify-between text-xs text-muted-foreground">
              <span className="font-mono tabular-nums">
                {artifacts.length} {artifacts.length === 1 ? "artifact" : "artifacts"}
              </span>
              {term || botFilter || typeFilter !== "All" ? (
                <ArtifactButton label="Reset filters" onClick={reset}>
                  <RotateCcw aria-hidden />
                </ArtifactButton>
              ) : null}
            </div>
          </div>
          <div className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto overscroll-contain p-2">
            {list.isPending ? (
              <Loading />
            ) : list.isError ? (
              <Failure title="Could not load artifacts" error={list.error}>
                <ArtifactRetry onClick={() => void list.refetch()} />
              </Failure>
            ) : artifacts.length ? (
              artifacts.map((item) => (
                <button
                  type="button"
                  key={item.id}
                  data-list-row
                  aria-current={active?.id === item.id ? "true" : undefined}
                  onClick={() => selectItem(item.id)}
                  className={cn(
                    "flex min-h-12 w-full shrink-0 items-center gap-2.5 rounded-lg px-3 py-2 text-left transition-colors",
                    active?.id === item.id ? "bg-secondary" : "hover:bg-accent/70 active:bg-accent",
                  )}
                >
                  <ArtifactIcon name={item.fileName} className="size-4 shrink-0 text-muted-foreground" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-sm font-medium" title={item.name}>
                      {item.name}
                    </div>
                    <div className="truncate font-mono text-xs text-muted-foreground tabular-nums">
                      v{item.version} · {sessionTime(Date.parse(item.modifiedAt))} · {botName(item.botId)}
                    </div>
                  </div>
                  <ChevronRight className="size-4 shrink-0 text-muted-foreground sm:hidden" aria-hidden />
                </button>
              ))
            ) : (
              <Empty title={all.length ? "No matching artifacts" : "No artifacts yet"}>
                {all.length
                  ? "Change the filters to see more artifacts."
                  : "Artifacts published by your Bots appear here."}
              </Empty>
            )}
          </div>
        </aside>
        {desktop || mobileDetailOpen ? (
          <section
            aria-label="Artifact detail"
            className="flex min-h-0 min-w-0 flex-1 flex-col bg-background"
          >
            {continuation.isError ? (
              <p role="alert" className="border-b border-border p-2 text-sm text-destructive">
                Could not open a writable session. Try again.
              </p>
            ) : null}
            {active && current && fileType(fileName) === "HTML" ? (
              <HtmlArtifactFrame
                kind="viewer"
                url={current.url}
                size={current.size}
                name={fileName}
                leading={leading}
                trailing={download}
                menu={artifactMenu}
              />
            ) : (
              <>
                <ArtifactToolbar leading={leading} framed>
                  {download}
                  {artifactMenu ? <ArtifactMenu label="More actions">{artifactMenu}</ArtifactMenu> : null}
                </ArtifactToolbar>
                <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-4">
                  {active && current ? (
                    <FilePreview entry={current} />
                  ) : historyId && history.isPending ? (
                    <Loading />
                  ) : historyId && history.isError ? (
                    <Failure title="Could not load version history" error={history.error}>
                      <ArtifactRetry onClick={() => void history.refetch()} />
                    </Failure>
                  ) : (
                    <Empty
                      title={
                        active && versionNumber
                          ? "Version unavailable"
                          : artifactId && !list.isPending
                            ? "Artifact unavailable"
                            : "Select an artifact"
                      }
                    >
                      Choose an artifact from the list to preview it.
                    </Empty>
                  )}
                </div>
              </>
            )}
          </section>
        ) : null}
      </div>
      {editing ? (
        <Modal
          title="Rename artifact"
          description={`Change the name of “${editing.name}”. Earlier links still open the same file.`}
          pending={rename.isPending}
          onClose={() => setEditing(undefined)}
          footer={
            <>
              <ArtifactButton
                label="Cancel"
                variant="secondary"
                disabled={rename.isPending}
                onClick={() => setEditing(undefined)}
              >
                <X aria-hidden />
              </ArtifactButton>
              <ArtifactButton
                label="Save"
                variant="default"
                type="submit"
                form="rename-artifact"
                disabled={rename.isPending || !name.trim()}
              >
                <Check aria-hidden />
              </ArtifactButton>
            </>
          }
        >
          <form
            id="rename-artifact"
            className="flex flex-col gap-2"
            onSubmit={(event) => {
              event.preventDefault();
              rename.mutate({ id: editing.id, to: name });
            }}
          >
            <Label htmlFor="artifact-name">Name</Label>
            <Input
              id="artifact-name"
              value={name}
              onChange={(event) => setName(event.target.value)}
              disabled={rename.isPending}
              autoFocus
              required
              maxLength={255}
            />
            {rename.isError ? <Failure title="Could not rename artifact" error={rename.error} /> : null}
          </form>
        </Modal>
      ) : null}

      {confirm ? (
        <Confirm
          title="Delete artifact?"
          description={`Delete “${confirm.name}” with all its versions? This action cannot be undone.`}
          confirmLabel="Delete artifact"
          pending={remove.isPending}
          error={remove.error}
          onCancel={() => setConfirm(undefined)}
          onConfirm={() => remove.mutate(confirm.id)}
        />
      ) : null}
    </MainPane>
  );
}

function FilePreview({ entry }: { entry: ArtifactVersion }) {
  const type = fileType(entry.fileName);
  const uiSpec = artifactUiSpecPattern.test(entry.fileName);

  const content = useQuery({
    queryKey: ["artifact-content", entry.url],
    enabled: type === "Markdown" || type === "Code",
    queryFn: async ({ signal }) => {
      const response = await fetch(entry.url, { signal });

      if (!response.ok) throw new Error("Could not load file");

      return (await response.text()).slice(0, 256 << 10);
    },
  });

  // The Local bridge rejects SVG static responses; Save uses the byte route.
  if (
    type === "Images" &&
    /\.svg$/i.test(entry.fileName) &&
    isNativeWorkspace() &&
    getWorkspaceInfo()?.isLocal
  )
    return <Empty title="SVG preview unavailable">Save this SVG, then open the saved file to view it.</Empty>;

  if (type === "Images")
    return (
      <img className="mx-auto max-h-[72vh] max-w-full object-contain" src={entry.url} alt={entry.fileName} />
    );

  // A PDF renders in a same-origin embed: the byte route serves it inline with the artifact
  // CSP sandbox and nosniff headers, and the toolbar above keeps Download as the fallback.
  // An iframe sandbox attribute breaks the browser PDF viewer (verified in Chromium), while
  // the viewer's own isolated context cannot reach the Dex origin.
  if (artifactPreviewKind(entry.fileName, entry.mimeType) === "pdf")
    return (
      <embed
        aria-label={`${entry.fileName} preview`}
        src={entry.url}
        type="application/pdf"
        className="h-[72vh] w-full rounded-lg border border-border bg-card"
      />
    );

  if (type === "Files") return <Empty title={entry.fileName}>Download this file to open it.</Empty>;

  if (content.isPending) return <Loading />;

  if (content.isError)
    return (
      <Failure title="Could not load file" error={content.error}>
        <ArtifactRetry onClick={() => void content.refetch()} />
      </Failure>
    );

  if (uiSpec)
    return (
      <div className="mx-auto max-w-3xl">
        <GenUIView text={content.data} interactive={false} className="my-0" />
      </div>
    );

  if (type === "Markdown")
    return (
      <article className="mx-auto max-w-3xl text-sm">
        <Markdown text={content.data} />
      </article>
    );

  return (
    <pre className="overflow-x-auto rounded-lg border border-border bg-card p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere]">
      {content.data}
    </pre>
  );
}
