import { useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ArrowUp, Folder, GitBranch, House } from "lucide-react";
import {
  listDirectoriesOptions,
  listRecentProjectsOptions,
  setSessionProjectMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { useBotId } from "../lib/bot-scope";
import { errorText, refreshSessions } from "../lib/queries";
import { Button } from "./ui/button";
import { Input } from "./ui/input";

export const sessionProjectSaveKey = (sessionId: number) => ["setSessionProject", sessionId];

export function ProjectBrowser({
  sessionId,
  cwd,
  runnerId,
  pending,
  onSaved,
}: {
  sessionId: number;
  cwd: string;
  runnerId?: string;
  pending: boolean;
  onSaved: () => void;
}) {
  const botId = useBotId();
  const pathInput = useRef<HTMLInputElement>(null);
  const [path, setPath] = useState(cwd || "~");
  const [draft, setDraft] = useState(cwd || "~");

  const listing = useQuery({
    ...listDirectoriesOptions({ query: { path, botId, runnerId } }),
    retry: false,
  });

  const recent = useQuery({
    ...listRecentProjectsOptions({ path: { botId }, query: { runnerId } }),
  });

  const save = useMutation({
    ...setSessionProjectMutation(),
    mutationKey: sessionProjectSaveKey(sessionId),
    onSuccess: async () => {
      await refreshSessions(botId);
      onSaved();
    },
  });

  function submit(directory: string) {
    save.mutate({ path: { botId, sessionId }, body: { cwd: directory } });
  }

  function navigate(directory: string) {
    setPath(directory);
    setDraft(directory);
    pathInput.current?.focus();
  }

  return (
    <section
      aria-label="Project directory"
      className="space-y-2 rounded-md border border-border bg-background p-2"
    >
      <p className="text-xs text-muted-foreground">Changes apply from the next message.</p>
      <div className="space-y-2">
        <section
          aria-label="Recent projects"
          className="grid max-h-24 min-w-0 shrink-0 gap-1 overflow-y-auto"
        >
          <h3 className="text-xs font-medium">Recent</h3>
          {recent.isPending ? (
            <p className="text-sm text-muted-foreground">Loading recent projects…</p>
          ) : null}
          {recent.isError ? (
            <p role="alert" className="text-sm text-destructive">
              {errorText(recent.error)}
            </p>
          ) : null}
          {recent.data?.projects.length === 0 ? (
            <p className="text-sm text-muted-foreground">No recent projects</p>
          ) : null}
          {recent.data?.projects.map((project) => (
            <Button
              key={project}
              variant="ghost"
              type="button"
              size="sm"
              className="min-w-0 justify-start text-xs"
              disabled={pending || save.isPending}
              onClick={() => submit(project)}
              title={project}
            >
              <Folder aria-hidden="true" />
              <span className="shrink-0">{folderName(project)}</span>
              {/* The start of a long path matters least, so the path is cut from the left. */}
              <span className="min-w-0 truncate text-muted-foreground [direction:rtl]">
                <bdi dir="ltr">{project}</bdi>
              </span>
            </Button>
          ))}
        </section>
        <form
          className="flex shrink-0 gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            event.stopPropagation();
            navigate(draft);
          }}
        >
          <Input
            ref={pathInput}
            aria-label="Directory path"
            value={draft === path && listing.data ? listing.data.path : draft}
            onChange={(event) => setDraft(event.target.value)}
          />
          <Button type="submit" variant="outline" size="sm">
            Browse
          </Button>
          <Button
            type="button"
            variant="outline"
            size="icon"
            aria-label="Up"
            disabled={!listing.data?.parent || listing.isFetching}
            onClick={() => navigate(listing.data!.parent)}
          >
            <ArrowUp />
          </Button>
          <Button
            type="button"
            variant="outline"
            size="icon"
            aria-label="Home"
            onClick={() => navigate(listing.data?.home || "~")}
          >
            <House />
          </Button>
        </form>
        <div
          className="grid max-h-36 content-start gap-1 overflow-y-auto"
          aria-label="Subdirectories"
          aria-busy={listing.isFetching}
        >
          {listing.isFetching ? (
            <p role="status" className="text-sm text-muted-foreground">
              Loading directories…
            </p>
          ) : null}
          {listing.isError ? (
            <p role="alert" className="text-sm text-destructive">
              {errorText(listing.error)}
            </p>
          ) : null}
          {!listing.isFetching && !listing.isError
            ? listing.data?.entries.map((entry) => (
                <Button
                  key={entry.path}
                  variant="ghost"
                  type="button"
                  size="sm"
                  className="min-w-0 justify-start text-xs"
                  onClick={() => navigate(entry.path)}
                >
                  {entry.git ? <GitBranch aria-label="Git repository" /> : <Folder aria-hidden="true" />}
                  <span className="truncate">{entry.name}</span>
                </Button>
              ))
            : null}
          {!listing.isFetching && listing.data?.entries.length === 0 ? (
            <p className="text-sm text-muted-foreground">No subdirectories</p>
          ) : null}
          {listing.data?.truncated ? (
            <p className="text-sm text-muted-foreground">
              Showing the first 500 folders. Enter a path to open another folder.
            </p>
          ) : null}
        </div>
      </div>
      {save.isError ? (
        <p role="alert" className="text-sm text-destructive">
          {errorText(save.error)}
        </p>
      ) : null}
      <div className="flex flex-wrap justify-end gap-1">
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={pending || save.isPending}
          onClick={() => submit("")}
        >
          Clear project
        </Button>
        <Button
          type="button"
          size="sm"
          disabled={pending || save.isPending || listing.isFetching || listing.isError || !listing.data}
          onClick={() => submit(listing.data!.path)}
        >
          {save.isPending ? "Saving…" : "Use this folder"}
        </Button>
      </div>
    </section>
  );
}

export function folderName(path: string) {
  return path.split("/").filter(Boolean).pop() || "/";
}
