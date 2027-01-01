import { useQuery } from "@tanstack/react-query";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { useState } from "react";
import { getSessionContextDetailsQueryKey } from "../api/generated/@tanstack/react-query.gen";
import { getSessionContextDetails } from "../api/generated/sdk.gen";
import type { ContextSnapshot, ContextTool } from "../api/generated/types.gen";
import { SegmentedControl } from "./segmented-control";
import { Button } from "./ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "./ui/collapsible";
import { Skeleton } from "./ui/skeleton";

const mode: Record<ContextTool["mode"], string> = {
  direct: "Direct",
  onDemand: "On demand",
  unknown: "Unknown",
};

const tokens = new Intl.NumberFormat("en-US");

export function ContextInspector({ botId, sessionId }: { botId: string; sessionId: number }) {
  const path = { botId, sessionId };

  const query = useQuery({
    queryKey: getSessionContextDetailsQueryKey({ path }),
    queryFn: async ({ signal }) => {
      const { data, response } = await getSessionContextDetails({ path, signal });

      if (!data) throw new Error("Details unavailable.", { cause: response?.status });

      return data;
    },
    gcTime: 0,
    staleTime: 0,
    retry: false,
  });

  if (query.isFetching || query.isPending)
    return <Skeleton className="h-48 w-full" aria-label="Loading snapshots" />;

  if (query.isError) {
    switch (query.error.cause) {
      case 403:
        return <p role="status">Details unavailable. Sign in as the Owner on a token-protected host.</p>;
      case 404:
        return <p role="status">Session unavailable.</p>;
      case 503:
        return <p role="status">Models are not ready. Try again shortly.</p>;
      default:
        return <p role="status">Details unavailable.</p>;
    }
  }

  if (query.data.external) return <p>External CLI request contents and tool definitions are unknown.</p>;

  if (!query.data.snapshots.length) return <p>No saved Dex snapshot in the active context.</p>;

  return <SnapshotList key={query.data.snapshots[0].id} snapshots={query.data.snapshots} />;
}

function SnapshotList({ snapshots }: { snapshots: ContextSnapshot[] }) {
  const [index, setIndex] = useState(0);
  const [view, setView] = useState<"sections" | "tools">("sections");
  const current = snapshots[index];

  return (
    <>
      <div className="flex items-center justify-between gap-2">
        <div>
          <h3 className="text-sm font-semibold">Snapshot #{current.id}</h3>
          <p className="text-muted-foreground">
            {current.afterInput ? "After input #" + current.afterInput : "Input unknown"} ·{" "}
            {index === 0 ? "Latest saved" : "Earlier"}
          </p>
        </div>
        {snapshots.length > 1 && (
          <div className="flex items-center gap-1">
            <Button
              variant="outline"
              size="icon-sm"
              className="dex-touch:size-11"
              aria-label="Older snapshot"
              disabled={index === snapshots.length - 1}
              onClick={() => setIndex(index + 1)}
            >
              <ChevronLeft />
            </Button>
            <Button
              variant="outline"
              size="icon-sm"
              className="dex-touch:size-11"
              aria-label="Newer snapshot"
              disabled={index === 0}
              onClick={() => setIndex(index - 1)}
            >
              <ChevronRight />
            </Button>
          </div>
        )}
      </div>
      <p className="my-2 text-muted-foreground">
        Saved on change before request hooks. Estimates here are unscaled. Context usage may adjust them to
        provider totals.
      </p>
      <SegmentedControl
        label="Snapshot breakdown"
        className="flex w-full"
        value={view}
        onChange={setView}
        options={[
          { id: "sections", label: "System · " + tokens.format(current.systemTokens) },
          { id: "tools", label: "Schemas · " + tokens.format(current.schemaTokens) },
        ]}
      />
      <div key={current.id + view} className="mt-2">
        <div className="flex justify-between gap-2 text-muted-foreground">
          <span>{view === "sections" ? "Dex sections" : "Tool availability"}</span>
          <span>Est. tokens</span>
        </div>
        {view === "sections" ? (
          <ul className="divide-y divide-border">
            {current.sections.map((row, i) => {
              const label = (
                <>
                  <span className="flex min-w-0 flex-1 flex-col items-start gap-0.5">
                    <span className="flex flex-wrap items-center gap-x-1 font-medium">
                      {row.name}
                      {row.name === "Dex guide" && row.content && (
                        <ChevronRight className="size-3 group-aria-expanded:rotate-90" />
                      )}
                    </span>
                    <span className="font-normal text-muted-foreground">
                      {row.source} · {row.dynamic ? "Dynamic" : "Resident"}
                      {row.repeated ? " · Unchanged" : ""}
                    </span>
                  </span>
                  <span>{tokens.format(row.tokens)}</span>
                </>
              );

              return (
                // oxlint-disable-next-line react/no-array-index-key -- Redacted sections can share a label. The snapshot is immutable.
                <li key={i}>
                  {row.name === "Dex guide" && row.content ? (
                    <Collapsible>
                      <CollapsibleTrigger
                        render={
                          <Button
                            variant="ghost"
                            className="group h-auto w-full justify-between gap-3 px-0 py-2 text-left text-xs whitespace-normal"
                          >
                            {label}
                          </Button>
                        }
                      />
                      <CollapsibleContent className="max-w-prose rounded-dex-field bg-muted p-3 whitespace-pre-wrap [overflow-wrap:anywhere]">
                        {row.content}
                      </CollapsibleContent>
                    </Collapsible>
                  ) : (
                    <div className="flex items-center justify-between gap-3 py-2">{label}</div>
                  )}
                </li>
              );
            })}
          </ul>
        ) : (
          <ul className="divide-y divide-border">
            {current.tools.map((tool, i) => (
              // oxlint-disable-next-line react/no-array-index-key -- Private definitions have the same redacted label.
              <li key={i} className="flex flex-wrap justify-between gap-2 py-2">
                <span className="flex-1 [overflow-wrap:anywhere]">{tool.name}</span>
                <span className="text-muted-foreground">{mode[tool.mode]}</span>
                <span className="w-12 text-right">{tokens.format(tool.tokens)}</span>
              </li>
            ))}
          </ul>
        )}
        <p className="mt-2 text-muted-foreground">
          {view === "sections"
            ? "Only verified public Dex text can expand. Unchanged compares consecutive snapshots."
            : "Each estimate includes the full definition. Availability describes Dex registration. Final provider tools are unknown."}
        </p>
      </div>
    </>
  );
}
