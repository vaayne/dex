import type { ReactNode } from "react";
import { Skeleton } from "./ui/skeleton";
import { Button } from "./ui/button";
import { errorText } from "../lib/queries";
import { cn } from "../lib/utils";

/** The failure block: a red dot, a title, the server text and an optional action. */
export function Failure({
  error,
  retry,
  title = "Could not load this data",
  children,
}: {
  error?: unknown;
  retry?: () => void;
  title?: string;
  children?: ReactNode;
}) {
  return (
    <div role="alert" className="rounded-md bg-red-tint px-3.5 py-3 text-xs">
      <div className="flex items-center gap-2 font-medium text-red">
        <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-red-solid" />
        {title}
      </div>
      {error ? (
        <p className="mt-1.5 pl-3.5 text-muted-foreground [overflow-wrap:anywhere]">{errorText(error)}</p>
      ) : null}
      {children ? (
        <div className="mt-1.5 pl-3.5 text-muted-foreground [overflow-wrap:anywhere]">{children}</div>
      ) : null}
      {retry ? (
        <div className="mt-2.5 pl-3.5">
          <Button size="xs" variant="secondary" onClick={retry}>
            Try again
          </Button>
        </div>
      ) : null}
    </div>
  );
}

const loadingRows = [
  { title: "w-1/2 max-w-24", detail: "w-2/3 max-w-40" },
  { title: "w-2/5 max-w-20", detail: "w-3/4 max-w-44" },
  { title: "w-3/5 max-w-28", detail: "w-1/2 max-w-36" },
] as const;

// The label of Loading is the status region. Rows mirror the loaded list geometry:
// avatar box, title and subtitle bars, and a trailing pill.
export function Loading({
  label = "Loading",
  rows = 3,
  bare = false,
  className,
}: {
  label?: string;
  rows?: number;
  bare?: boolean;
  className?: string;
}) {
  return (
    <div role="status" aria-label={label} className={cn("w-full", className)}>
      <div
        aria-hidden
        className={cn(
          "overflow-hidden divide-y divide-border",
          bare ? "" : "rounded-xl border border-border bg-card",
        )}
      >
        {Array.from({ length: rows }, (_, index) => {
          const width = loadingRows[index % loadingRows.length]!;

          return (
            <div key={index} className="flex min-h-14 items-center gap-3 px-4 py-3">
              <Skeleton className="size-8 shrink-0 rounded-lg dex-touch:size-10" />
              <div className="flex min-w-0 flex-1 flex-col gap-2">
                <div className="flex items-center justify-between gap-2">
                  <Skeleton className={cn("h-3.5 rounded-full", width.title)} />
                  <Skeleton className="h-3 w-8 shrink-0 rounded-full" />
                </div>
                <Skeleton className={cn("h-3 rounded-full", width.detail)} />
              </div>
              <Skeleton className="h-5 w-12 shrink-0 rounded-full" />
            </div>
          );
        })}
      </div>
    </div>
  );
}

export function Spinner({ className }: { className?: string }) {
  return (
    <span
      aria-hidden
      className={cn(
        "inline-block size-3 shrink-0 dex-anim-spin-fast rounded-full border-[1.5px] border-ring border-t-foreground",
        className,
      )}
    />
  );
}
