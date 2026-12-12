import { useState, useSyncExternalStore, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import {
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Ellipsis,
  Eye,
  FolderSearch,
  MessageSquarePlus,
  PanelLeft,
  Pencil,
  Trash2,
} from "lucide-react";
import type { Artifact, ArtifactVersion } from "../api/generated/types.gen";
import {
  createBotSession,
  deleteArtifact,
  getMainSession,
  getSession,
  renameArtifact,
  setSessionProject,
} from "../api/generated/sdk.gen";
import {
  listArtifactsOptions,
  listArtifactVersionsOptions,
  listBotsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { isNativeMac, postNativeHost, useNativeBackOverlay } from "../lib/native-host";
import { putSessionDraft } from "../lib/session-draft";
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
import { ArtifactDownload, HtmlArtifactFrame } from "../components/artifact-preview";
import { Confirm } from "../components/confirm";
import { Modal } from "../components/dialog";
import { Failure, Loading } from "../components/feedback";
import { Empty, MainPane } from "../components/page";
import { GenUIView } from "../components/bot/genui-view";
import { Markdown } from "../components/bot/transcript";
import { getWorkspaceInfo } from "../components/workspace-settings";
import { Button } from "../components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "../components/ui/dropdown-menu";
import { Input } from "../components/ui/input";
import { Label } from "../components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";

const typeFilters = ["All", "HTML", "Markdown", "Images", "Code", "Files"] as const;

type TypeFilter = (typeof typeFilters)[number];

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

function FilterChip({
  selected,
  children,
  onClick,
}: {
  selected: boolean;
  children: ReactNode;
  onClick: () => void;
}) {
  return (
    <Button
      size="xs"
      variant={selected ? "secondary" : "ghost"}
      aria-pressed={selected}
      onClick={onClick}
      className="h-11 min-w-11 rounded-full px-2 text-xs sm:h-6 sm:min-w-0"
    >
      {children}
    </Button>
  );
}

function SourceLink({
  bot,
  session,
  children,
  className,
}: {
  bot: string;
  session: number;
  children: ReactNode;
  className?: string;
}) {
  return session > 0 ? (
    <Link
      className={className}
      to="/b/$botId/s/$sessionId"
      params={{ botId: bot, sessionId: String(session) }}
    >
      {children}
    </Link>
  ) : (
    <Link className={className} to="/b/$botId" params={{ botId: bot }}>
      {children}
    </Link>
  );
}

export function ArtifactsPage({
  artifactId,
  versionNumber,
  sessionId,
  botFilter,
  onSelectArtifact,
  onSelectVersion,
  onBotFilterChange,
}: {
  artifactId?: string;
  versionNumber?: number;
  sessionId?: number;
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
  const [search, setSearch] = useState("");
  const [typeFilter, setTypeFilter] = useState<TypeFilter>("All");
  const [versionsOpen, setVersionsOpen] = useState(false);
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState("");
  const [confirm, setConfirm] = useState(false);
  const list = useQuery({ ...listArtifactsOptions({ query: {} }), staleTime: 0 });
  const botsQuery = useQuery(listBotsOptions());
  const bots = botsQuery.data?.bots ?? [];
  const botName = (id: string) => bots.find((bot) => bot.id === id)?.name ?? id;
  const all = list.data?.artifacts ?? [];
  const term = search.trim().toLowerCase();

  const matching = all.filter((item) =>
    [item.name, item.fileName, botName(item.botId), String(item.sessionId)].some((field) =>
      field.toLowerCase().includes(term),
    ),
  );

  const byType = matching.filter((item) => typeFilter === "All" || fileType(item.fileName) === typeFilter);
  const artifacts = byType.filter((item) => !botFilter || item.botId === botFilter);
  // Explicit deep links can name older versions from a different Bot than the list row.
  const explicit = artifactId ? all.find((item) => item.id === artifactId) : undefined;
  const active = artifactId ? explicit : desktop ? artifacts[0] : undefined;
  const mobileDetailOpen = !desktop && Boolean(artifactId);

  function reset() {
    setSearch("");
    setTypeFilter("All");

    if (botFilter) onBotFilterChange(undefined);
  }

  useNativeBackOverlay(mobileDetailOpen, () => onSelectArtifact(undefined));
  useNativeBackOverlay(versionsOpen, () => setVersionsOpen(false));

  const history = useQuery({
    ...listArtifactVersionsOptions({ path: { artifactId: active?.id ?? "" } }),
    enabled: Boolean(active),
    staleTime: 0,
  });

  const versions = [...(history.data?.versions ?? [])].reverse();

  const current = history.isError
    ? undefined
    : versionNumber
      ? versions.find((entry) => entry.version === versionNumber)
      : ((explicit && sessionId ? versions.find((entry) => entry.sessionId === sessionId) : undefined) ??
        versions[0]);

  const fileName = current?.fileName ?? active?.fileName ?? "";
  const localMac = isNativeMac() && getWorkspaceInfo()?.isLocal;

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
      setEditing(false);
      await refresh();
    },
    onError: () => void refresh(),
  });

  const remove = useMutation({
    mutationFn: (id: string) => deleteArtifact({ path: { artifactId: id }, throwOnError: true }),
    onSuccess: async () => {
      setConfirm(false);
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
      let target = source?.data ?? (await getMainSession({ path: { botId }, throwOnError: true })).data;

      if (target.readOnly) {
        const cwd = target.cwd;
        target = (await createBotSession({ path: { botId }, throwOnError: true })).data;
        await setSessionProject({
          path: { botId, sessionId: target.id },
          body: { cwd: cwd ?? "" },
          throwOnError: true,
        });
      }

      putSessionDraft(
        botId,
        target.id,
        `Continue editing the artifact ${item.name} (ID ${item.id}, version ${entry.version}). Copy it into your working directory with artifact_get, edit the copy, and publish it with artifact_publish and artifactId ${item.id}.`,
      );

      if (target.main) await navigate({ to: "/b/$botId", params: { botId } });
      else await navigate({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(target.id) } });
    },
  });

  function selectItem(id?: string) {
    setVersionsOpen(false);
    continuation.reset();
    onSelectArtifact(id);
  }

  const listControl = desktop ? (
    <Button
      size="icon-sm"
      variant="ghost"
      aria-label={listOpen ? "Hide artifact list" : "Show artifact list"}
      title={listOpen ? "Hide artifact list" : "Show artifact list"}
      onClick={() => setListOpen(!listOpen)}
    >
      <PanelLeft aria-hidden />
    </Button>
  ) : (
    <Button
      size="icon-sm"
      variant="ghost"
      className="size-11"
      aria-label="All artifacts"
      onClick={() => selectItem()}
    >
      <ChevronLeft aria-hidden />
    </Button>
  );

  const leading = active ? (
    <div className="flex min-w-0 flex-1 items-center gap-0.5 sm:gap-1.5">
      {listControl}
      <h1 id="page-title" title={active.name} className="min-w-0 truncate text-sm font-medium">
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
                  <SourceLink
                    bot={entry.botId}
                    session={entry.sessionId}
                    className="shrink-0 text-muted-foreground hover:underline"
                  >
                    {entry.sessionId ? `#${entry.sessionId} ↗` : "Main ↗"}
                  </SourceLink>
                </li>
              ))}
            </ul>
          </PopoverContent>
        </Popover>
      ) : null}
      {current ? (
        <SourceLink
          bot={current.botId}
          session={current.sessionId}
          className="hidden shrink-0 rounded-md bg-secondary px-2 py-1 text-xs text-muted-foreground hover:underline xl:block"
        >
          {current.sessionId ? `#${current.sessionId} ↗` : "Main ↗"}
        </SourceLink>
      ) : null}
    </div>
  ) : (
    listControl
  );

  const artifactMenu =
    active && current ? (
      <>
        <DropdownMenuItem
          onClick={() => {
            if (current.sessionId > 0)
              void navigate({
                to: "/b/$botId/s/$sessionId",
                params: { botId: current.botId, sessionId: String(current.sessionId) },
              });
            else void navigate({ to: "/b/$botId", params: { botId: current.botId } });
          }}
        >
          Go to source chat
        </DropdownMenuItem>
        <DropdownMenuItem
          disabled={continuation.isPending}
          onClick={() => continuation.mutate({ item: active, entry: current })}
        >
          <MessageSquarePlus aria-hidden />
          Continue editing
        </DropdownMenuItem>
        {localMac ? (
          <>
            <DropdownMenuItem
              onClick={() =>
                postNativeHost({ op: "quickLookArtifact", artifactId: active.id, version: current.version })
              }
            >
              <Eye aria-hidden />
              Quick Look
            </DropdownMenuItem>
            <DropdownMenuItem
              onClick={() =>
                postNativeHost({ op: "revealArtifact", artifactId: active.id, version: current.version })
              }
            >
              <FolderSearch aria-hidden />
              Reveal in Finder
            </DropdownMenuItem>
          </>
        ) : null}
        <DropdownMenuSeparator />
        <DropdownMenuItem
          onClick={() => {
            rename.reset();
            setName(active.name);
            setEditing(true);
          }}
        >
          <Pencil aria-hidden />
          Rename
        </DropdownMenuItem>
        <DropdownMenuItem
          variant="destructive"
          onClick={() => {
            remove.reset();
            setConfirm(true);
          }}
        >
          <Trash2 aria-hidden />
          Delete
        </DropdownMenuItem>
      </>
    ) : null;

  const download = current ? <ArtifactDownload url={current.url} name={fileName} /> : null;

  const actions = artifactMenu ? (
    <>
      {download}
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            <Button
              size="icon-sm"
              variant="ghost"
              className="size-11 sm:size-8"
              aria-label="More actions"
              title="More actions"
            />
          }
        >
          <Ellipsis aria-hidden />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-52">
          {artifactMenu}
        </DropdownMenuContent>
      </DropdownMenu>
    </>
  ) : null;

  return (
    <MainPane headerTitle="Artifacts">
      <div className="flex h-full min-h-0">
        {(desktop ? listOpen : !mobileDetailOpen) ? (
          <aside
            aria-label="Artifact files"
            className="flex min-h-0 min-w-0 flex-1 flex-col bg-sidebar/30 sm:w-64 sm:flex-none sm:border-r sm:border-border lg:w-72"
          >
            <div className="space-y-2 border-b border-border p-2.5">
              <Input
                type="search"
                aria-label="Search artifacts"
                placeholder="Search artifacts…"
                value={search}
                onChange={(event) => setSearch(event.target.value)}
              />
              {bots.length > 1 || botFilter ? (
                <div role="group" aria-label="Filter by bot" className="flex flex-wrap gap-1">
                  <FilterChip selected={!botFilter} onClick={() => onBotFilterChange(undefined)}>
                    All bots <span className="tabular-nums">{byType.length}</span>
                  </FilterChip>
                  {bots.map((bot) => (
                    <FilterChip
                      key={bot.id}
                      selected={botFilter === bot.id}
                      onClick={() => onBotFilterChange(bot.id)}
                    >
                      {bot.name}{" "}
                      <span className="tabular-nums">
                        {byType.filter((item) => item.botId === bot.id).length}
                      </span>
                    </FilterChip>
                  ))}
                </div>
              ) : null}
              <div role="group" aria-label="Filter by type" className="flex flex-wrap gap-1">
                {typeFilters.map((type) => (
                  <FilterChip key={type} selected={type === typeFilter} onClick={() => setTypeFilter(type)}>
                    {type}
                  </FilterChip>
                ))}
              </div>
              <div className="flex min-h-6 items-center justify-between text-xs text-muted-foreground">
                <span className="font-mono tabular-nums">
                  {artifacts.length} {artifacts.length === 1 ? "artifact" : "artifacts"}
                </span>
                {term || botFilter || typeFilter !== "All" ? (
                  <Button size="xs" variant="ghost" onClick={reset}>
                    Reset
                  </Button>
                ) : null}
              </div>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-2">
              {list.isPending ? (
                <Loading />
              ) : list.isError ? (
                <Failure
                  title="Could not load artifacts"
                  error={list.error}
                  retry={() => void list.refetch()}
                />
              ) : artifacts.length ? (
                artifacts.map((item) => (
                  <button
                    type="button"
                    key={item.id}
                    aria-current={active?.id === item.id ? "true" : undefined}
                    onClick={() => selectItem(item.id)}
                    className={cn(
                      "flex min-h-12 w-full items-center gap-2.5 rounded-lg px-2 text-left hover:bg-accent",
                      active?.id === item.id && "bg-secondary",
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
                    ? "Change the filters to see more files."
                    : "Files published by your Bots appear here."}
                </Empty>
              )}
            </div>
          </aside>
        ) : null}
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
                <header className="flex min-h-11 shrink-0 items-center gap-1 border-b border-border px-1.5">
                  {leading}
                  {actions}
                </header>
                <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-4">
                  {active && current ? (
                    <FilePreview entry={current} />
                  ) : active && history.isPending ? (
                    <Loading />
                  ) : active && history.isError ? (
                    <Failure
                      title="Could not load version history"
                      error={history.error}
                      retry={() => void history.refetch()}
                    />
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
                      Choose a file from the list to preview it.
                    </Empty>
                  )}
                </div>
              </>
            )}
          </section>
        ) : null}
      </div>
      {active && editing ? (
        <Modal
          title="Rename artifact"
          description="Change the name of this artifact. Earlier links still open the same file."
          pending={rename.isPending}
          onClose={() => setEditing(false)}
          footer={
            <>
              <Button variant="secondary" disabled={rename.isPending} onClick={() => setEditing(false)}>
                Cancel
              </Button>
              <Button type="submit" form="rename-artifact" disabled={rename.isPending || !name.trim()}>
                Save
              </Button>
            </>
          }
        >
          <form
            id="rename-artifact"
            className="flex flex-col gap-2"
            onSubmit={(event) => {
              event.preventDefault();
              rename.mutate({ id: active.id, to: name });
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

      {active && confirm ? (
        <Confirm
          title="Delete artifact?"
          description={`Delete “${active.name}” with all its versions? This action cannot be undone.`}
          confirmLabel="Delete artifact"
          pending={remove.isPending}
          error={remove.error}
          onCancel={() => setConfirm(false)}
          onConfirm={() => remove.mutate(active.id)}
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

  if (type === "Images")
    return (
      <img className="mx-auto max-h-[72vh] max-w-full object-contain" src={entry.url} alt={entry.fileName} />
    );

  if (type === "Files") return <Empty title={entry.fileName}>Download this file to open it.</Empty>;

  if (content.isPending) return <Loading />;

  if (content.isError)
    return <Failure title="Could not load file" error={content.error} retry={() => void content.refetch()} />;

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
