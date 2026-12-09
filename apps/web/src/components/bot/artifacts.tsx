import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import {
  createBotSession,
  deleteArtifact,
  getSession,
  renameArtifact,
  setSessionProject,
} from "../../api/generated/sdk.gen";
import {
  listArtifactsOptions,
  listArtifactVersionsOptions,
  listBotsOptions,
} from "../../api/generated/@tanstack/react-query.gen";
import type { Artifact } from "../../api/generated/types.gen";
import { useBotId } from "../../lib/bot-scope";
import { putSessionDraft } from "../../lib/session-draft";
import {
  handoffNativeArtifactLink,
  isNativeMac,
  isNativeWorkspace,
  postNativeHost,
} from "../../lib/native-host";
import { sessionTime } from "../../lib/sessions";
import { getWorkspaceInfo } from "../workspace-settings";
import { Markdown } from "./transcript";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { Label } from "../ui/label";
import { Modal } from "../dialog";
import { Confirm } from "../confirm";
import { Failure } from "../feedback";
import { RadioSegments } from "../form";

type Scope = "session" | "bot" | "all";

const scopes = [
  { value: "session", label: "This session" },
  { value: "bot", label: "This bot" },
  { value: "all", label: "All bots" },
] as const;

// Only the first 256 KiB of a text file shows in the preview.
const textLimit = 256 * 1024;

function reference(item: Artifact, version: number) {
  return `Continue editing the artifact ${item.name} (ID ${item.id}, version ${version}). Copy it into your working directory with artifact_get, edit the copy, and publish it with artifact_publish and artifactId ${item.id}.`;
}

/** The Artifacts dialog. The parent mounts it to open it. */
export function Artifacts({ sessionId, onClose }: { sessionId: number; onClose: () => void }) {
  const botId = useBotId();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [scope, setScope] = useState<Scope>("bot");
  const [selectedId, setSelectedId] = useState<string>();
  const [versionNumber, setVersionNumber] = useState<number>();
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState("");
  const [confirm, setConfirm] = useState(false);

  const list = useQuery({
    ...listArtifactsOptions({
      query: scope === "session" ? { botId, sessionId } : scope === "bot" ? { botId } : {},
    }),
    // Files changed outside Dex have no stream hint. Fetch when the panel opens.
    staleTime: 0,
  });

  const selected = list.data?.artifacts.find((item) => item.id === selectedId);
  const bots = useQuery(listBotsOptions());
  const botName = (id: string) => bots.data?.bots.find((bot) => bot.id === id)?.name ?? id;

  const history = useQuery({
    ...listArtifactVersionsOptions({ path: { artifactId: selectedId ?? "" } }),
    enabled: !!selectedId,
    staleTime: 0,
  });

  // The API lists Versions oldest first. The panel shows the newest first.
  const versions = history.data ? [...history.data.versions].reverse() : [];
  const path = (artifactId: string) => ({ artifactId });
  const refresh = () => queryClient.invalidateQueries({ queryKey: [{ _id: "listArtifacts" }] });

  const rename = useMutation({
    mutationFn: ({ id, to }: { id: string; to: string }) =>
      renameArtifact({ path: path(id), body: { name: to }, throwOnError: true }),
    onSuccess: async () => {
      setEditing(false);
      await refresh();
    },
    onError: () => void refresh(),
  });

  const remove = useMutation({
    mutationFn: (id: string) => deleteArtifact({ path: path(id), throwOnError: true }),
    onSuccess: async () => {
      setConfirm(false);
      setSelectedId(undefined);
      await refresh();
    },
    onError: () => void refresh(),
  });

  // The selected Version drives every action. Until the history loads, the latest Version stands in.
  const current = versions.find((v) => v.version === versionNumber) ?? versions[0];
  const version = current?.version ?? selected?.version ?? 0;
  // The Version URL always opens the same bytes, also after a rename or a later Version.
  const url = current?.url ?? selected?.url ?? "";
  const fileName = current?.fileName ?? selected?.fileName ?? "";

  const localMac = isNativeMac() && getWorkspaceInfo()?.isLocal;
  const markdown = !!selected && /\.(md|mdown|markdown)$/i.test(fileName);
  const image = !!selected && /\.(png|jpe?g|gif|webp|svg)$/i.test(fileName);
  const text = !!selected && /\.(txt|json|csv|log|ya?ml)$/i.test(fileName);
  const html = !!selected && /\.html?$/i.test(fileName);

  const content = useQuery({
    queryKey: ["artifact-content", url],
    enabled: markdown || text,
    queryFn: async () => {
      const response = await fetch(url, { headers: { Range: `bytes=0-${textLimit - 1}` } });

      if (!response.ok) throw new Error("Could not load file");

      return (await response.text()).slice(0, textLimit);
    },
  });

  const continuation = useMutation({
    mutationFn: async ({ item, number }: { item: Artifact; number: number }) => {
      const source = await getSession({
        path: { botId, sessionId },
        throwOnError: true,
      });

      let target = source.data;

      if (target.readOnly) {
        const session = await createBotSession({ path: { botId }, throwOnError: true });
        target = session.data;
        await setSessionProject({
          path: { botId, sessionId: target.id },
          body: { cwd: source.data.cwd ?? "" },
          throwOnError: true,
        });
      }

      putSessionDraft(botId, target.id, reference(item, number));
      onClose();

      if (target.main) await navigate({ to: "/b/$botId", params: { botId } });
      else await navigate({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(target.id) } });
    },
  });

  return (
    <Modal
      title="Artifacts"
      description="Files that bots handed over. Choose a scope to list them. Each publish adds a version."
      onClose={onClose}
      footer={
        <Button variant="secondary" onClick={onClose}>
          Close
        </Button>
      }
    >
      <RadioSegments
        label="Artifact scope"
        options={scopes}
        value={scope}
        onChange={(next) => {
          setScope(next);
          setSelectedId(undefined);
          setVersionNumber(undefined);
          setEditing(false);
        }}
      />
      {list.isPending ? (
        <p>Loading artifacts…</p>
      ) : list.isError ? (
        <Failure title="Could not load artifacts" error={list.error} retry={() => void list.refetch()} />
      ) : !list.data.artifacts.length ? (
        <p className="text-sm text-muted-foreground">No artifacts yet.</p>
      ) : (
        <div className="flex flex-col gap-2" aria-label="Artifact files">
          {list.data.artifacts.map((item) => (
            <Button
              key={item.id}
              variant={selectedId === item.id ? "secondary" : "outline"}
              className="h-auto justify-start whitespace-normal text-left [overflow-wrap:anywhere]"
              onClick={() => {
                setSelectedId(item.id);
                setVersionNumber(undefined);
                setEditing(false);
                continuation.reset();
              }}
            >
              {item.name} <span className="text-muted-foreground">v{item.version}</span>
              {scope === "all" ? <span className="text-muted-foreground"> {botName(item.botId)}</span> : null}
            </Button>
          ))}
        </div>
      )}
      {selected && !list.isError ? (
        <div className="flex min-w-0 flex-col gap-3">
          <strong className="text-sm [overflow-wrap:anywhere]">{selected.name}</strong>
          <div className="flex flex-wrap items-center gap-2">
            <a
              className="text-sm text-primary underline"
              href={url}
              download={fileName}
              onClick={(event) => {
                if (handoffNativeArtifactLink(url)) event.preventDefault();
              }}
            >
              Download
            </a>
            {localMac ? (
              <>
                <Button
                  size="xs"
                  variant="secondary"
                  onClick={() =>
                    postNativeHost({
                      op: "quickLookArtifact",
                      artifactId: selected.id,
                      version,
                    })
                  }
                >
                  Quick Look
                </Button>
                <Button
                  size="xs"
                  variant="secondary"
                  onClick={() =>
                    postNativeHost({
                      op: "revealArtifact",
                      artifactId: selected.id,
                      version,
                    })
                  }
                >
                  Reveal in Finder
                </Button>
              </>
            ) : null}
            <Button
              size="xs"
              variant="secondary"
              disabled={continuation.isPending}
              onClick={() => continuation.mutate({ item: selected, number: version })}
            >
              Continue editing
            </Button>
            <Button
              size="xs"
              variant="secondary"
              onClick={() => {
                rename.reset();
                setName(selected.name);
                setEditing(true);
              }}
            >
              Rename
            </Button>
            <Button
              size="xs"
              variant="destructive"
              onClick={() => {
                remove.reset();
                setConfirm(true);
              }}
            >
              Delete
            </Button>
          </div>
          {versions.length > 1 ? (
            <ul className="flex flex-col gap-1" aria-label="Version history">
              {versions.map((entry) => (
                <li key={entry.version} className="flex min-w-0 flex-wrap items-center gap-x-2">
                  <Button
                    size="xs"
                    variant={entry.version === version ? "secondary" : "ghost"}
                    aria-pressed={entry.version === version}
                    aria-label={`Version ${entry.version}`}
                    onClick={() => setVersionNumber(entry.version)}
                  >
                    v{entry.version}
                  </Button>
                  <span className="text-xs text-muted-foreground [overflow-wrap:anywhere]">
                    {sessionTime(Date.parse(entry.createdAt))} · {botName(entry.botId)}
                  </span>
                  {entry.sessionId ? (
                    <Link
                      className="text-xs text-primary underline"
                      to="/b/$botId/s/$sessionId"
                      params={{ botId: entry.botId, sessionId: String(entry.sessionId) }}
                      onClick={onClose}
                    >
                      Session {entry.sessionId}
                    </Link>
                  ) : null}
                </li>
              ))}
            </ul>
          ) : null}
          {continuation.isError ? <p role="alert">Could not open a writable session. Try again.</p> : null}
          {markdown || text ? (
            content.isPending ? (
              <p>Loading file…</p>
            ) : content.isError ? (
              <p role="alert">Could not load file.</p>
            ) : markdown ? (
              <div className="max-h-96 overflow-auto text-sm">
                <Markdown text={content.data} />
              </div>
            ) : (
              <pre className="max-h-96 overflow-auto rounded-md border bg-muted/40 p-2 text-xs whitespace-pre-wrap [overflow-wrap:anywhere]">
                {content.data}
              </pre>
            )
          ) : image ? (
            <img className="max-h-96 max-w-full object-contain" src={url} alt={selected.name} />
          ) : html ? (
            // Native hosts inject the host bridge into every frame (Android dexLocal needs no token),
            // so native never frames Artifact HTML. The server CSP sandbox is a second layer on Web.
            isNativeWorkspace() ? (
              <p className="text-sm text-muted-foreground">Save this file to open it.</p>
            ) : (
              <iframe
                className="h-96 w-full rounded-md border bg-background"
                title={selected.name}
                sandbox="allow-scripts"
                referrerPolicy="no-referrer"
                src={url}
              />
            )
          ) : (
            <p className="text-sm text-muted-foreground">Download this file to open it.</p>
          )}
        </div>
      ) : null}
      {selected && editing ? (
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
              rename.mutate({ id: selected.id, to: name });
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
      {selected && confirm ? (
        <Confirm
          title="Delete artifact?"
          description={`Delete “${selected.name}” with all its versions? This action cannot be undone.`}
          confirmLabel="Delete artifact"
          pending={remove.isPending}
          error={remove.error}
          onCancel={() => setConfirm(false)}
          onConfirm={() => remove.mutate(selected.id)}
        />
      ) : null}
    </Modal>
  );
}
