/* oxlint-disable */
import * as React from "react";
import { ChevronRight } from "lucide-react";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { cn } from "@/lib/utils";

function Trace({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div data-slot="trace" className={cn("flex min-w-0 flex-col gap-2 text-sm", className)} {...props} />
  );
}

function TraceLine({
  className,
  status,
  ...props
}: React.ComponentProps<"div"> & {
  status?: "running" | "error" | "pending";
}) {
  return (
    <div
      data-slot="trace-line"
      data-status={status}
      className={cn(
        "flex min-w-0 items-center gap-1.5",
        status === "error" && "text-destructive",
        status === "running" && "[&_[data-slot=trace-title]]:dex-shimmer",
        className,
      )}
      {...props}
    />
  );
}

function TraceIcon({ className, ...props }: React.ComponentProps<"span">) {
  return (
    <span
      data-slot="trace-icon"
      className={cn("flex size-4 shrink-0 items-center justify-center [&>svg]:size-3.5", className)}
      {...props}
    />
  );
}

function TraceTitle({ className, ...props }: React.ComponentProps<"span">) {
  return (
    <span data-slot="trace-title" className={cn("min-w-0 truncate font-medium", className)} {...props} />
  );
}

function TraceDescription({ className, ...props }: React.ComponentProps<"span">) {
  return (
    <span
      data-slot="trace-description"
      className={cn("min-w-0 truncate text-xs text-muted-foreground", className)}
      {...props}
    />
  );
}

function TraceCollapsible({ className, ...props }: React.ComponentProps<typeof Collapsible>) {
  return (
    <Collapsible
      data-slot="trace-collapsible"
      className={cn("flex w-full min-w-0 flex-col", className)}
      {...props}
    />
  );
}

function TraceCollapsibleTrigger({
  className,
  children,
  ...props
}: React.ComponentProps<typeof CollapsibleTrigger>) {
  return (
    <CollapsibleTrigger
      data-slot="trace-collapsible-trigger"
      className={cn(
        "group/trace-collapsible-trigger flex w-fit max-w-full min-w-0 cursor-pointer items-center gap-1 rounded-lg text-left text-sm text-muted-foreground transition-colors outline-none hover:text-foreground focus-visible:ring-3 focus-visible:ring-ring/30 has-[[data-status=error]]:text-destructive has-[[data-status=error]]:hover:text-destructive max-sm:min-h-11 pointer-coarse:min-h-11",
        className,
      )}
      {...props}
    >
      {children}
      <ChevronRight
        aria-hidden
        className="size-3.5 shrink-0 text-muted-foreground/70 duration-200 group-aria-expanded/trace-collapsible-trigger:rotate-90 motion-safe:transition-transform"
      />
    </CollapsibleTrigger>
  );
}

function TraceCollapsibleContent({
  className,
  children,
  ...props
}: React.ComponentProps<typeof CollapsibleContent>) {
  return (
    <CollapsibleContent
      data-slot="trace-collapsible-content"
      className={cn(
        "h-(--collapsible-panel-height) min-w-0 overflow-hidden transition-[height] duration-200 data-ending-style:h-0 data-starting-style:h-0",
        className,
      )}
      {...props}
    >
      <div className="mt-2 mb-1 ml-[calc(--spacing(2)-1px)] min-w-0 border-l border-border pr-1 pl-4 leading-relaxed wrap-break-word text-muted-foreground">
        {children}
      </div>
    </CollapsibleContent>
  );
}

export {
  Trace,
  TraceCollapsible,
  TraceCollapsibleContent,
  TraceCollapsibleTrigger,
  TraceDescription,
  TraceIcon,
  TraceLine,
  TraceTitle,
};
