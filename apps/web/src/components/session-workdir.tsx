import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowUp, Folder, GitBranch, House } from "lucide-react";
import {
  listDirectoriesOptions,
  listRecentWorkdirsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { errorText } from "../lib/queries";
import { Button } from "./ui/button";
import { Input } from "./ui/input";

export function folderName(path: string) {
  return path.split("/").filter(Boolean).pop() || "/";
}

// Listing a directory can open a remote connection. Only open it on request.
export function DirectoryBrowser({
  botId,
  runnerId,
  value,
  onChange,
  disabled,
  inherited,
  placeholder,
}: {
  botId?: string;
  runnerId: string;
  value: string;
  onChange: (path: string) => void;
  disabled: boolean;
  inherited: string;
  placeholder?: string;
}) {
  const [view, setView] = useState<"recent" | "browse">();
  const [path, setPath] = useState("");

  const recent = useQuery({
    ...listRecentWorkdirsOptions({ path: { botId: botId ?? "" }, query: { runnerId } }),
    enabled: Boolean(botId) && view === "recent",
    staleTime: 0,
    retry: false,
  });

  const listQuery = botId ? { path, botId, runnerId } : { path, runnerId };

  const listing = useQuery({
    ...listDirectoriesOptions({ query: listQuery }),
    enabled: view === "browse" && Boolean(runnerId),
    staleTime: 0,
    retry: false,
  });

  function browse(next: string) {
    if (disabled || !runnerId) return;
    setView("browse");
    setPath(next || "~");
    onChange(next || "~");
  }

  const active = view === "browse" ? listing : recent;

  return (
    <fieldset disabled={disabled} className="min-w-0 space-y-2">
      <legend className="mb-1 text-xs font-medium">Working directory</legend>
      <Input
        aria-label="Directory path"
        placeholder={placeholder ?? (inherited || "Bot workspace")}
        value={value}
        className="max-sm:h-11 max-sm:text-base"
        onChange={(e) => {
          setView(undefined);
          onChange(e.target.value);
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter" && !e.nativeEvent.isComposing) {
            e.preventDefault();

            if (!disabled) browse(value || inherited);
          }
        }}
      />
      <div className="flex flex-wrap gap-x-1 gap-y-3">
        {botId ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            aria-pressed={view === "recent"}
            onClick={() => setView("recent")}
          >
            Recent
          </Button>
        ) : null}
        <Button
          type="button"
          size="sm"
          variant="outline"
          aria-pressed={view === "browse"}
          onClick={() => browse(value || inherited)}
        >
          Browse
        </Button>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          onClick={() => {
            setView(undefined);
            onChange("");
          }}
        >
          Reset path
        </Button>
      </div>
      {view ? (
        <div
          className="grid max-h-56 content-start gap-1 overflow-y-auto rounded-md border border-border p-1 text-xs text-muted-foreground"
          aria-busy={active.isFetching}
        >
          {view === "browse" ? (
            <div className="flex items-center gap-1">
              <Button
                type="button"
                size="icon"
                className="dex-touch-row min-w-11"
                variant="ghost"
                aria-label="Home"
                onClick={() => browse(listing.data?.home || "~")}
              >
                <House />
              </Button>
              <Button
                type="button"
                size="icon"
                className="dex-touch-row min-w-11"
                variant="ghost"
                aria-label="Up"
                disabled={!listing.data?.parent || listing.isFetching}
                onClick={() => browse(listing.data!.parent)}
              >
                <ArrowUp />
              </Button>
              <span className="min-w-0 truncate" title={listing.data?.path}>
                {listing.data?.path}
              </span>
            </div>
          ) : null}
          {active.isFetching ? (
            <p role="status">Loading directories…</p>
          ) : active.isError ? (
            <p role="alert">{errorText(active.error)}</p>
          ) : view === "recent" ? (
            <>
              {recent.data?.workdirs.length === 0 ? <p>No recent working directories</p> : null}
              {recent.data?.workdirs.map((workdir) => (
                <Button
                  type="button"
                  key={workdir}
                  size="sm"
                  variant="ghost"
                  className="dex-touch-row min-w-0 justify-start"
                  title={workdir}
                  onClick={() => {
                    onChange(workdir);
                    setView(undefined);
                  }}
                >
                  <Folder />
                  <span className="truncate [direction:rtl]">
                    <bdi dir="ltr">{workdir}</bdi>
                  </span>
                </Button>
              ))}
            </>
          ) : (
            <>
              {listing.data?.entries.map((entry) => (
                <Button
                  key={entry.path}
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="dex-touch-row min-w-0 justify-start"
                  onClick={() => browse(entry.path)}
                >
                  {entry.git ? <GitBranch aria-label="Git repository" /> : <Folder />}
                  <span className="truncate">{entry.name}</span>
                </Button>
              ))}
              {listing.data?.entries.length === 0 ? <p>No subdirectories</p> : null}
              {listing.data?.truncated ? (
                <p>Showing the first 500 folders. Enter a path to open another folder.</p>
              ) : null}
            </>
          )}
        </div>
      ) : null}
    </fieldset>
  );
}
