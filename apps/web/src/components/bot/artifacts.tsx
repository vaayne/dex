import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import {
  createBotSession,
  deleteArtifact,
  getSession,
  renameArtifact,
  setSessionProject,
} from "../../api/generated/sdk.gen";
import { listArtifactsOptions } from "../../api/generated/@tanstack/react-query.gen";
import type { Artifact } from "../../api/generated/types.gen";
import { useBotId } from "../../lib/bot-scope";
import { putSessionDraft } from "../../lib/session-draft";
import { handoffNativeArtifactLink, isNativeMac, postNativeHost } from "../../lib/native-host";
import { getWorkspaceInfo } from "../workspace-settings";
import { Markdown } from "./transcript";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { Label } from "../ui/label";
import { Modal } from "../dialog";
import { Confirm } from "../confirm";
import { Failure } from "../feedback";

function reference(item: Artifact) {
  return `Continue editing the artifact ${item.name} (ID ${item.id}, version ${item.version}). Copy it into your workspace with artifact_get, edit the copy, and publish it with artifact_publish and artifactId ${item.id}.`;
}

/** The Artifacts dialog. The parent mounts it to open it. */
export function Artifacts({ sessionId, onClose }: { sessionId: number; onClose: () => void }) {
  const botId = useBotId();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [selectedId, setSelectedId] = useState<string>();
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState("");
  const [confirm, setConfirm] = useState(false);

  const list = useQuery({
    ...listArtifactsOptions({ path: { botId } }),
    // Files changed outside Dex have no stream hint. Fetch when the panel opens.
    staleTime: 0,
  });

  const selected = list.data?.artifacts.find((item) => item.id === selectedId);
  const path = (artifactId: string) => ({ botId, artifactId });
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

  // The Version URL always opens the same bytes, also after a rename or a later Version.
  const url = selected?.url ?? "";

  const localMac = isNativeMac() && getWorkspaceInfo()?.isLocal;
  const markdown = !!selected && /\.(md|mdown|markdown)$/i.test(selected.fileName);
  const image = !!selected && /\.(png|jpe?g|gif|webp)$/i.test(selected.fileName);

  const content = useQuery({
    queryKey: ["artifact-content", url],
    enabled: markdown,
    queryFn: async () => {
      const response = await fetch(url);

      if (!response.ok) throw new Error("Could not load file");

      return response.text();
    },
  });

  const continuation = useMutation({
    mutationFn: async (item: Artifact) => {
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

      putSessionDraft(botId, target.id, reference(item));
      onClose();

      if (target.main) await navigate({ to: "/b/$botId", params: { botId } });
      else await navigate({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(target.id) } });
    },
  });

  return (
    <Modal
      title="Artifacts"
      description="Files that this bot handed over. All sessions in this bot show the same list. Each publish adds a version."
      onClose={onClose}
      footer={
        <Button variant="secondary" onClick={onClose}>
          Close
        </Button>
      }
    >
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
                setEditing(false);
                continuation.reset();
              }}
            >
              {item.name} <span className="text-muted-foreground">v{item.version}</span>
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
              download={selected.fileName}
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
                      botId,
                      artifactId: selected.id,
                      version: selected.version,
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
                      botId,
                      artifactId: selected.id,
                      version: selected.version,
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
              onClick={() => continuation.mutate(selected)}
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
          {continuation.isError ? <p role="alert">Could not open a writable session. Try again.</p> : null}
          {markdown ? (
            content.isPending ? (
              <p>Loading file…</p>
            ) : content.isError ? (
              <p role="alert">Could not load file.</p>
            ) : (
              <div className="max-h-96 overflow-auto text-sm">
                <Markdown text={content.data} />
              </div>
            )
          ) : image ? (
            <img className="max-h-96 max-w-full object-contain" src={url} alt={selected.name} />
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
