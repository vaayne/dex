import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";

export type StatusBadgeTone = "neutral" | "positive" | "notice" | "negative" | "accent";

export type StatusBadgeStatus =
  | "ready"
  | "in_progress"
  | "in_review"
  | "done"
  | "cancelled"
  | "blocked"
  | "needs_attention"
  | "needs_input"
  | "waiting"
  | "working"
  | "deciding"
  | "queued"
  | "failed"
  | "offline"
  | "idle";

const statusMeta: Record<StatusBadgeStatus, { label: string; tone: StatusBadgeTone }> = {
  ready: { label: "Ready", tone: "neutral" },
  in_progress: { label: "In progress", tone: "accent" },
  in_review: { label: "In review", tone: "notice" },
  done: { label: "Done", tone: "positive" },
  cancelled: { label: "Cancelled", tone: "neutral" },
  blocked: { label: "Blocked", tone: "notice" },
  needs_attention: { label: "Needs attention", tone: "notice" },
  needs_input: { label: "Needs input", tone: "notice" },
  waiting: { label: "Waiting", tone: "neutral" },
  working: { label: "Working", tone: "accent" },
  deciding: { label: "Deciding", tone: "accent" },
  queued: { label: "Queued", tone: "neutral" },
  failed: { label: "Failed", tone: "negative" },
  offline: { label: "Offline", tone: "neutral" },
  idle: { label: "Idle", tone: "neutral" },
};

const toneClasses: Record<StatusBadgeTone, string> = {
  neutral: "bg-secondary text-muted-foreground",
  positive: "bg-green-tint text-green",
  notice: "bg-orange-tint text-orange",
  negative: "bg-red-tint text-red",
  accent: "bg-primary/10 text-primary",
};

const dotClasses: Record<StatusBadgeTone, string> = {
  neutral: "bg-muted-foreground",
  positive: "bg-green-solid",
  notice: "bg-orange-solid",
  negative: "bg-red-solid",
  accent: "bg-primary",
};

export function statusBadgeMeta(status: StatusBadgeStatus) {
  return statusMeta[status];
}

export function StatusBadge({
  status,
  label,
  tone,
  dot = true,
  size = "md",
  className,
  ...props
}: React.ComponentProps<typeof Badge> & {
  status: StatusBadgeStatus;
  tone?: StatusBadgeTone;
  label?: string;
  dot?: boolean;
  size?: "sm" | "md";
}) {
  const meta = statusMeta[status];
  const resolvedTone = tone ?? meta.tone;

  return (
    <Badge
      data-slot="status-badge"
      data-status={status}
      data-tone={resolvedTone}
      className={cn(
        toneClasses[resolvedTone],
        size === "sm" ? "h-5 px-1.5 text-xs" : "h-6 px-2 text-xs",
        className,
      )}
      {...props}
    >
      {dot && (
        <span
          aria-hidden
          data-status-dot
          className={cn("status-badge-dot size-1.5 rounded-full", dotClasses[resolvedTone])}
        />
      )}
      {label ?? meta.label}
    </Badge>
  );
}
