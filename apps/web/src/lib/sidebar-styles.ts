/** Shared sidebar row geometry and the existing sidebar-accent selection pill (no leading bar). */
export const sidebarRowLead = "flex w-7 shrink-0 items-center justify-center";

export const sidebarCurrent =
  "relative aria-[current=page]:bg-sidebar-accent aria-[current=page]:font-semibold aria-[current=page]:text-sidebar-accent-foreground aria-[current=page]:ring-1 aria-[current=page]:ring-primary/15 aria-[current=page]:focus-visible:ring-2 aria-[current=page]:focus-visible:ring-ring";

export const sidebarRow =
  "dex-touch-row flex h-9 min-w-0 w-full items-center justify-start gap-2.5 rounded-dex-group border-0 px-2 text-dex-detail dex-touch:text-dex-body font-medium text-muted-foreground hover:bg-accent/60 hover:text-foreground";
