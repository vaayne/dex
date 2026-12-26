import { cn } from "../lib/utils";

export function ShortcutBadge({ keys, className }: { keys: string; className?: string }) {
  return (
    <kbd
      aria-hidden
      className={cn(
        "shrink-0 rounded-md border border-border bg-popover px-1.5 py-0.5 font-mono text-xs font-medium text-foreground shadow-sm",
        className,
      )}
    >
      {keys}
    </kbd>
  );
}
