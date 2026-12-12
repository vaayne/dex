import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import {
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  CodeXml,
  Copy,
  Download,
  Ellipsis,
  ExternalLink,
  Eye,
  FileCode,
  FolderSearch,
  MessageSquarePlus,
  Pencil,
  Trash2,
} from "lucide-react";
import type { Artifact } from "../api/generated/types.gen";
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
import { useBotId } from "../lib/bot-scope";
import {
  handoffNativeArtifactLink,
  isNativeMac,
  isNativeWorkspace,
  postNativeHost,
  useNativeBackOverlay,
} from "../lib/native-host";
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
import { Confirm } from "../components/confirm";
import { Modal } from "../components/dialog";
import { Failure, Loading } from "../components/feedback";
import { Select } from "../components/form";
import { Empty, MainPane } from "../components/page";
import { GenUIView } from "../components/bot/genui-view";
import { Markdown } from "../components/bot/transcript";
import { getWorkspaceInfo } from "../components/workspace-settings";
import { Button, buttonVariants } from "../components/ui/button";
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

// Only the first 256 KiB of a text file shows in the preview.
const textLimit = 256 * 1024;

export { ArtifactIcon };

function reference(item: Artifact, version: number) {
  return `Continue editing the artifact ${item.name} (ID ${item.id}, version ${version}). Copy it into your working directory with artifact_get, edit the copy, and publish it with artifact_publish and artifactId ${item.id}.`;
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
  const botId = useBotId();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [versionsOpen, setVersionsOpen] = useState(false);
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState("");
  const [confirm, setConfirm] = useState(false);

  const list = useQuery({
    ...listArtifactsOptions({ query: botFilter ? { botId: botFilter } : {} }),
    // Files changed outside Dex have no stream hint. Fetch when the page opens.
    staleTime: 0,
  });

  const botsQuery = useQuery(listBotsOptions());
  const bots = botsQuery.data?.bots ?? [];
  const multiBot = bots.length > 1;
  const isActiveBot = (id: string) => bots.some((bot) => bot.id === id);
  const botName = (id: string) => bots.find((bot) => bot.id === id)?.name ?? "Deleted Bot";

  const artifacts = list.data?.artifacts ?? [];
  const explicitlySelected = artifactId ? artifacts.find((item) => item.id === artifactId) : undefined;
  // Desktop always shows the first item so the preview pane is never blank; mobile starts on the list.
  const active = explicitlySelected ?? artifacts[0];
  const mobileDetailOpen = Boolean(explicitlySelected);

  useNativeBackOverlay(mobileDetailOpen, () => {
    setVersionsOpen(false);
    setEditing(false);
    setConfirm(false);
    onSelectArtifact(undefined);
  });

  useNativeBackOverlay(versionsOpen, () => setVersionsOpen(false));

  const history = useQuery({
    ...listArtifactVersionsOptions({ path: { artifactId: active?.id ?? "" } }),
    enabled: Boolean(active?.id),
    staleTime: 0,
  });

  // The API lists Versions oldest first. The UI shows newest first.
  const versions = history.data ? [...history.data.versions].reverse() : [];
  const current = versions.find((entry) => entry.version === versionNumber) ?? versions[0];
  const version = current?.version ?? active?.version ?? 0;
  // The Version URL always opens the same bytes, also after a rename or a later Version.
  const url = current?.url ?? active?.url ?? "";
  const fileName = current?.fileName ?? active?.fileName ?? "";

  const localMac = isNativeMac() && getWorkspaceInfo()?.isLocal;
  const uiSpec = Boolean(active) && artifactUiSpecPattern.test(fileName);
  const markdown = Boolean(active) && artifactMarkdownPattern.test(fileName);
  const image = Boolean(active) && artifactImagePattern.test(fileName);
  const text = Boolean(active) && !uiSpec && artifactTextPattern.test(fileName);
  const html = Boolean(active) && artifactHtmlPattern.test(fileName);

  const content = useQuery({
    queryKey: ["artifact-content", url],
    enabled: Boolean(url) && (uiSpec || markdown || text),
    queryFn: async () => {
      const response = await fetch(url);

      if (!response.ok) throw new Error("Could not load file");

      return (await response.text()).slice(0, textLimit);
    },
  });

  const refresh = () => queryClient.invalidateQueries({ queryKey: [{ _id: "listArtifacts" }] });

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
    mutationFn: async ({ item, number }: { item: Artifact; number: number }) => {
      const source = sessionId
        ? await getSession({ path: { botId, sessionId }, throwOnError: true })
        : await getMainSession({ path: { botId }, throwOnError: true });

      let target = source.data;

      if (target.readOnly) {
        const created = await createBotSession({ path: { botId }, throwOnError: true });
        target = created.data;
        await setSessionProject({
          path: { botId, sessionId: target.id },
          body: { cwd: source.data.cwd ?? "" },
          throwOnError: true,
        });
      }

      putSessionDraft(botId, target.id, reference(item, number));

      if (target.main) await navigate({ to: "/b/$botId", params: { botId } });
      else await navigate({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(target.id) } });
    },
  });

  const selectItem = (id: string) => {
    setVersionsOpen(false);
    setEditing(false);
    setConfirm(false);
    continuation.reset();
    onSelectArtifact(id);
  };

  if (list.isPending) {
    return (
      <MainPane>
        <div className="mx-auto max-w-[816px] px-6 py-8">
          <Loading />
        </div>
      </MainPane>
    );
  }

  if (list.isError) {
    return (
      <MainPane>
        <div className="mx-auto max-w-[816px] px-6 py-8">
          <Failure title="Could not load artifacts" error={list.error} retry={() => void list.refetch()} />
        </div>
      </MainPane>
    );
  }

  if (!artifacts.length) {
    return (
      <MainPane>
        <div className="mx-auto flex max-w-[640px] flex-col gap-5 px-4 py-8 sm:px-6 sm:py-12">
          {multiBot ? (
            <div className="flex items-center justify-between gap-2">
              <h1 id="page-title" className="text-lg font-semibold text-foreground">
                Artifacts
              </h1>
              <Select
                aria-label="Filter by bot"
                className="h-8 w-auto text-xs"
                value={botFilter ?? ""}
                onChange={(event) => onBotFilterChange(event.target.value || undefined)}
              >
                <option value="">All bots</option>
                {bots.map((bot) => (
                  <option key={bot.id} value={bot.id}>
                    {bot.name}
                  </option>
                ))}
              </Select>
            </div>
          ) : (
            <h1 id="page-title" className="sr-only">
              Artifacts
            </h1>
          )}
          <Empty title={botFilter ? `No artifacts from ${botName(botFilter)}` : "No artifacts yet"}>
            {botFilter
              ? "Switch back to All bots to see files published by other Bots."
              : "Files published by your Bots appear here with previews and version history."}
          </Empty>
        </div>
      </MainPane>
    );
  }

  return (
    <MainPane>
      <div className="flex h-full min-h-0 flex-col md:flex-row">
        <aside
          aria-label="Artifact files"
          className={cn(
            "min-h-0 flex-col border-border bg-sidebar/30 md:flex md:w-72 md:shrink-0 md:border-r lg:w-80",
            mobileDetailOpen ? "hidden" : "flex flex-1 md:flex-initial",
          )}
        >
          <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-border px-4">
            <span className="font-mono text-xs text-muted-foreground tabular-nums">
              {artifacts.length} {artifacts.length === 1 ? "artifact" : "artifacts"}
            </span>
            {multiBot ? (
              <Select
                aria-label="Filter by bot"
                className="h-7 w-auto max-w-36 text-xs"
                value={botFilter ?? ""}
                onChange={(event) => {
                  onBotFilterChange(event.target.value || undefined);
                  onSelectArtifact(undefined);
                }}
              >
                <option value="">All bots</option>
                {bots.map((bot) => (
                  <option key={bot.id} value={bot.id}>
                    {bot.name}
                  </option>
                ))}
              </Select>
            ) : null}
          </div>
          <div className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto overscroll-contain p-2">
            {artifacts.map((item) => {
              const isSelected = active?.id === item.id;
              const showBot = multiBot && !botFilter;

              return (
                <button
                  key={item.id}
                  type="button"
                  aria-current={isSelected ? "true" : undefined}
                  onClick={() => selectItem(item.id)}
                  className={cn(
                    "group flex min-h-12 w-full items-center gap-2.5 rounded-lg px-3 py-2 text-left transition-colors",
                    isSelected
                      ? "bg-secondary text-foreground"
                      : "text-foreground hover:bg-accent/70 active:bg-accent",
                  )}
                >
                  <ArtifactIcon
                    name={item.name}
                    className={cn(
                      "size-4 shrink-0",
                      isSelected ? "text-foreground" : "text-muted-foreground",
                    )}
                  />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-sm font-medium [overflow-wrap:anywhere]">{item.name}</div>
                    <div className="mt-0.5 truncate font-mono text-xs text-muted-foreground tabular-nums">
                      v{item.version} · {sessionTime(Date.parse(item.modifiedAt))}
                      {showBot ? ` · ${botName(item.botId)}` : ""}
                    </div>
                  </div>
                  <ChevronRight aria-hidden className="size-4 shrink-0 text-muted-foreground md:hidden" />
                </button>
              );
            })}
          </div>
        </aside>

        {active ? (
          <div
            className={cn(
              "min-h-0 min-w-0 flex-1 flex-col bg-background",
              mobileDetailOpen ? "flex" : "hidden md:flex",
            )}
          >
            <header className="flex shrink-0 flex-col gap-2.5 border-b border-border px-4 py-3 sm:flex-row sm:items-center sm:justify-between sm:gap-x-4 sm:px-6 sm:py-2.5">
              <div className="flex min-w-0 items-center gap-2 sm:flex-1">
                <Button
                  size="icon-sm"
                  variant="ghost"
                  aria-label="All artifacts"
                  className="-ml-1.5 shrink-0 md:hidden"
                  onClick={() => onSelectArtifact(undefined)}
                >
                  <ChevronLeft className="size-4" aria-hidden />
                </Button>
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <h1
                      id="page-title"
                      className="min-w-0 truncate text-sm font-semibold text-foreground [overflow-wrap:anywhere]"
                    >
                      {active.name}
                    </h1>
                    {versions.length > 1 ? (
                      <Popover open={versionsOpen} onOpenChange={setVersionsOpen}>
                        <PopoverTrigger
                          render={
                            <Button
                              size="xs"
                              variant="secondary"
                              aria-label={`Version ${version} of ${versions.length}`}
                              className="h-6 gap-1 px-2 font-mono text-xs tabular-nums"
                            />
                          }
                        >
                          <span>v{version}</span>
                          <ChevronDown className="size-3 text-muted-foreground" aria-hidden />
                        </PopoverTrigger>
                        <PopoverContent align="start" className="w-72 p-1.5">
                          <div className="px-2 py-1.5 text-xs font-semibold text-foreground">
                            Version history
                          </div>
                          <ul
                            className="flex max-h-64 flex-col gap-0.5 overflow-y-auto"
                            aria-label="Version history"
                          >
                            {versions.map((entry) => {
                              const currentEntry = entry.version === version;

                              return (
                                <li
                                  key={entry.version}
                                  className={cn(
                                    "flex items-center justify-between gap-2 rounded-md px-2 py-1.5 text-xs",
                                    currentEntry ? "bg-secondary" : "hover:bg-accent",
                                  )}
                                >
                                  <button
                                    type="button"
                                    aria-pressed={currentEntry}
                                    aria-label={`Version ${entry.version}`}
                                    onClick={() => {
                                      onSelectVersion(entry.version);
                                      setVersionsOpen(false);
                                    }}
                                    className="flex min-w-0 flex-1 items-center gap-2 text-left"
                                  >
                                    <span className="shrink-0 font-mono font-medium text-foreground tabular-nums">
                                      v{entry.version}
                                    </span>
                                    <span className="min-w-0 truncate text-muted-foreground tabular-nums">
                                      {sessionTime(Date.parse(entry.createdAt))} · {botName(entry.botId)}
                                    </span>
                                  </button>
                                  {entry.sessionId && isActiveBot(entry.botId) ? (
                                    <Link
                                      className="shrink-0 text-primary hover:underline"
                                      to="/b/$botId/s/$sessionId"
                                      params={{ botId: entry.botId, sessionId: String(entry.sessionId) }}
                                    >
                                      Session {entry.sessionId}
                                    </Link>
                                  ) : null}
                                </li>
                              );
                            })}
                          </ul>
                        </PopoverContent>
                      </Popover>
                    ) : (
                      <span className="shrink-0 rounded-md bg-secondary px-1.5 py-0.5 font-mono text-xs text-muted-foreground tabular-nums">
                        v{version}
                      </span>
                    )}
                  </div>
                  {current ? (
                    <div className="mt-0.5 flex flex-wrap items-center gap-x-2 text-xs text-muted-foreground tabular-nums">
                      <span>{sessionTime(Date.parse(current.createdAt))}</span>
                      {multiBot ? <span>· {botName(current.botId)}</span> : null}
                      {current.sessionId && isActiveBot(current.botId) ? (
                        <>
                          <span aria-hidden>·</span>
                          <Link
                            className="text-primary hover:underline"
                            to="/b/$botId/s/$sessionId"
                            params={{ botId: current.botId, sessionId: String(current.sessionId) }}
                          >
                            Session {current.sessionId}
                          </Link>
                        </>
                      ) : null}
                    </div>
                  ) : null}
                </div>
              </div>

              <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                <Button
                  size="sm"
                  disabled={continuation.isPending}
                  onClick={() => continuation.mutate({ item: active, number: version })}
                >
                  <MessageSquarePlus className="size-3.5" aria-hidden />
                  Continue editing
                </Button>
                <a
                  className={buttonVariants({ variant: "secondary", size: "sm" })}
                  href={url}
                  download={fileName}
                  onClick={(event) => {
                    if (handoffNativeArtifactLink(url)) event.preventDefault();
                  }}
                >
                  <Download className="size-3.5" aria-hidden />
                  Download
                </a>
                {localMac ? (
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() =>
                      postNativeHost({
                        op: "quickLookArtifact",
                        artifactId: active.id,
                        version,
                      })
                    }
                  >
                    <Eye className="size-3.5" aria-hidden />
                    Quick Look
                  </Button>
                ) : null}
                <DropdownMenu>
                  <DropdownMenuTrigger
                    render={
                      <Button size="icon-sm" variant="ghost" aria-label="More actions" title="More actions" />
                    }
                  >
                    <Ellipsis className="size-4" aria-hidden />
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="w-48">
                    {localMac ? (
                      <>
                        <DropdownMenuItem
                          onClick={() =>
                            postNativeHost({
                              op: "revealArtifact",
                              artifactId: active.id,
                              version,
                            })
                          }
                        >
                          <FolderSearch aria-hidden />
                          Reveal in Finder
                        </DropdownMenuItem>
                        <DropdownMenuSeparator />
                      </>
                    ) : null}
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
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            </header>

            <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 py-5 sm:px-6 sm:py-6">
              {continuation.isError ? (
                <p role="alert" className="mb-4 text-sm text-destructive">
                  Could not open a writable session. Try again.
                </p>
              ) : null}

              {uiSpec || markdown || text ? (
                content.isPending ? (
                  <Loading />
                ) : content.isError ? (
                  <Failure
                    title="Could not load file"
                    error={content.error}
                    retry={() => void content.refetch()}
                  />
                ) : uiSpec ? (
                  <div className="mx-auto max-w-3xl">
                    <GenUIView text={content.data} interactive={false} className="my-0" />
                  </div>
                ) : markdown ? (
                  <article className="mx-auto max-w-3xl text-sm">
                    <Markdown text={content.data} />
                  </article>
                ) : (
                  <pre className="overflow-x-auto rounded-lg border border-border bg-card p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">
                    {content.data}
                  </pre>
                )
              ) : image ? (
                <div className="flex items-center justify-center rounded-lg border border-border bg-card p-4">
                  <img className="max-h-[72vh] max-w-full object-contain" src={url} alt={active.name} />
                </div>
              ) : html ? (
                <HtmlArtifactPreview key={url} name={active.name} url={url} localMac={Boolean(localMac)} />
              ) : (
                <div className="mx-auto flex max-w-md flex-col items-center gap-3 rounded-lg border border-border bg-card px-6 py-10 text-center">
                  <ArtifactIcon name={active.name} className="size-8 text-muted-foreground" />
                  <p className="text-sm font-medium text-foreground [overflow-wrap:anywhere]">
                    {active.name}
                  </p>
                  <p className="text-xs text-muted-foreground">Download this file to open it.</p>
                </div>
              )}
            </div>
          </div>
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

function HtmlArtifactPreview({ name, url, localMac }: { name: string; url: string; localMac: boolean }) {
  const nativeHost = isNativeWorkspace();
  const [view, setView] = useState<"preview" | "source">("preview");
  const [copied, setCopied] = useState(false);

  const source = useQuery({
    queryKey: ["artifact-content", url],
    enabled: view === "source" && Boolean(url),
    queryFn: async () => {
      const response = await fetch(url);

      if (!response.ok) throw new Error("Could not load file");

      return (await response.text()).slice(0, textLimit);
    },
  });

  const copySource = () => {
    if (!source.data) return;

    void navigator.clipboard?.writeText(source.data).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    });
  };

  return (
    <div className="flex flex-col overflow-hidden rounded-lg border border-border bg-card">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border/80 bg-muted/35 px-3 py-1.5">
        <span className="font-mono text-xs text-muted-foreground">
          {nativeHost ? "HTML" : "HTML · Sandboxed preview"}
        </span>
        <div className="flex items-center gap-1.5">
          {view === "source" && source.data ? (
            <Button size="xs" variant="ghost" onClick={copySource} className="h-6 gap-1 px-2 text-xs">
              {copied ? <Check className="size-3" aria-hidden /> : <Copy className="size-3" aria-hidden />}
              <span>{copied ? "Copied" : "Copy"}</span>
            </Button>
          ) : null}
          <Button
            size="xs"
            variant="ghost"
            onClick={() => setView((prev) => (prev === "source" ? "preview" : "source"))}
            className="h-6 gap-1 px-2 text-xs"
          >
            {view === "source" ? (
              <>
                <Eye className="size-3" aria-hidden />
                <span>Preview</span>
              </>
            ) : (
              <>
                <CodeXml className="size-3" aria-hidden />
                <span>Source</span>
              </>
            )}
          </Button>
          {!nativeHost ? (
            <a
              className={buttonVariants({
                variant: "ghost",
                size: "xs",
                className: "h-6 gap-1 px-2 text-xs",
              })}
              href={url}
              target="_blank"
              rel="noreferrer"
            >
              <ExternalLink className="size-3" aria-hidden />
              <span>Open in new tab</span>
            </a>
          ) : null}
        </div>
      </div>

      {view === "source" ? (
        source.isPending ? (
          <div className="p-6">
            <Loading />
          </div>
        ) : source.isError ? (
          <div className="p-6">
            <Failure title="Could not load file" error={source.error} retry={() => void source.refetch()} />
          </div>
        ) : (
          <pre className="max-h-[72vh] overflow-auto p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">
            {source.data}
          </pre>
        )
      ) : nativeHost ? (
        // Native hosts inject the host bridge into every frame (Android dexLocal needs no token),
        // so native never frames Artifact HTML. The server CSP sandbox is a second layer on Web.
        <div className="mx-auto flex max-w-md flex-col items-center gap-3 px-6 py-12 text-center">
          <FileCode aria-hidden className="size-8 text-muted-foreground" />
          <p className="text-sm font-medium text-foreground">{name}</p>
          <p className="text-xs text-muted-foreground">
            {localMac
              ? "Use Quick Look or Download to view this HTML file safely."
              : "Save this file to open it."}
          </p>
        </div>
      ) : (
        <iframe
          className="h-[72vh] min-h-[420px] w-full bg-card"
          title={name}
          sandbox="allow-scripts"
          referrerPolicy="no-referrer"
          src={url}
        />
      )}
    </div>
  );
}
