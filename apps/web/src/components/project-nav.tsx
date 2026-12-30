import { useState } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Folder, Plus } from "lucide-react";
import {
  createProjectMutation,
  listProjectsOptions,
  listBotsQueryKey,
} from "../api/generated/@tanstack/react-query.gen";
import { boardAttentionOptions } from "../lib/board-attention";
import { queryClient } from "../lib/queries";
import { newId } from "../lib/utils";
import { AdaptiveOverlay } from "./dialog";
import { Input } from "./form";
import { Button } from "./ui/button";
import { Failure } from "./feedback";

function projectRequestId() {
  const stamp = Date.now().toString(16).padStart(12, "0");

  return stamp.slice(0, 8) + "-" + stamp.slice(8) + "-7" + newId().slice(15);
}

function projectRoute(id: number) {
  return { to: "/b/$botId/s/$sessionId" as const, params: { botId: "coordinator", sessionId: String(id) } };
}

export function ProjectNav({ onNavigate }: { onNavigate?: () => void }) {
  const projects = useQuery(listProjectsOptions());
  const attention = useQuery(boardAttentionOptions());

  const unread = new Set(
    attention.data?.sessions
      .filter((s) => s.botId === "coordinator" && (s.state === "done" || s.state === "failed"))
      .map((s) => s.id),
  );

  const [creating, setCreating] = useState(false);

  return (
    <nav aria-label="Projects" className="flex flex-col gap-0.5">
      <div className="mt-2 flex items-center justify-between px-2 pt-1 pb-2">
        <h2 className="text-xs font-medium text-muted-foreground">Projects</h2>
        <button
          type="button"
          aria-label="New project"
          title="New project"
          onClick={() => setCreating(true)}
          className="flex size-6 items-center justify-center rounded-dex-field text-muted-foreground hover:bg-accent hover:text-foreground pointer-coarse:size-11"
        >
          <Plus className="size-3.5" aria-hidden />
        </button>
      </div>
      {projects.data?.projects.map((p) => (
        <Link
          key={p.id}
          {...projectRoute(p.mainSessionId)}
          onClick={onNavigate}
          activeProps={{ className: "bg-accent text-accent-foreground" }}
          className="flex items-center gap-2 rounded-dex-field px-2 py-2 text-sm hover:bg-accent"
        >
          <Folder className="size-4 shrink-0" aria-hidden />
          <span className="truncate">{p.name}</span>
          {unread.has(p.mainSessionId) ? (
            <span role="img" aria-label="Unread" className="ml-auto size-2 rounded-full bg-primary" />
          ) : null}
        </Link>
      ))}
      {projects.error ? <Failure error={projects.error} /> : null}
      {creating ? <CreateProject close={() => setCreating(false)} onNavigate={onNavigate} /> : null}
    </nav>
  );
}

function CreateProject({ close, onNavigate }: { close: () => void; onNavigate?: () => void }) {
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [instructions, setInstructions] = useState("");
  const [requestId, setRequestId] = useState(projectRequestId);

  const create = useMutation({
    ...createProjectMutation(),
    onSuccess: async (project) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: listProjectsOptions().queryKey }),
        queryClient.invalidateQueries({ queryKey: listBotsQueryKey() }),
      ]);
      close();
      onNavigate?.();
      await navigate(projectRoute(project.mainSessionId));
    },
  });

  return (
    <AdaptiveOverlay
      title="Create project"
      pending={create.isPending}
      onClose={close}
      footer={
        <Button type="submit" form="new-project" disabled={!name.trim() || create.isPending}>
          Create project
        </Button>
      }
    >
      <form
        id="new-project"
        className="flex flex-col gap-4"
        onChange={() => {
          if (create.isError) {
            create.reset();
            setRequestId(projectRequestId());
          }
        }}
        onSubmit={(event) => {
          event.preventDefault();

          if (!create.isPending && name.trim())
            create.mutate({ body: { name: name.trim(), instructions, requestId } });
        }}
      >
        <label>
          Project name
          <Input value={name} disabled={create.isPending} onChange={(e) => setName(e.target.value)} />
        </label>
        <label>
          Instructions (optional)
          <Input
            value={instructions}
            disabled={create.isPending}
            onChange={(e) => setInstructions(e.target.value)}
          />
        </label>
        {create.error ? <Failure error={create.error} /> : null}
      </form>
    </AdaptiveOverlay>
  );
}
