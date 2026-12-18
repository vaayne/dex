/* oxlint-disable */
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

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

type StatusBadgeMeta = {
  label: string;
  tone: "neutral" | "accent" | "success" | "warning" | "danger";
  marker: "ring" | "dot" | "check" | "dash" | "cross" | "alert";
};

const statusMeta: Record<StatusBadgeStatus, StatusBadgeMeta> = {
  ready: { label: "Ready", tone: "neutral", marker: "ring" },
  in_progress: { label: "In progress", tone: "accent", marker: "dot" },
  in_review: { label: "In review", tone: "warning", marker: "alert" },
  done: { label: "Done", tone: "success", marker: "check" },
  cancelled: { label: "Cancelled", tone: "neutral", marker: "cross" },
  blocked: { label: "Blocked", tone: "warning", marker: "alert" },
  needs_attention: { label: "Needs attention", tone: "warning", marker: "alert" },
  needs_input: { label: "Needs input", tone: "warning", marker: "alert" },
  waiting: { label: "Waiting", tone: "neutral", marker: "dash" },
  working: { label: "Working", tone: "accent", marker: "dot" },
  deciding: { label: "Deciding", tone: "accent", marker: "dot" },
  queued: { label: "Queued", tone: "neutral", marker: "dash" },
  failed: { label: "Failed", tone: "danger", marker: "cross" },
  offline: { label: "Offline", tone: "neutral", marker: "dash" },
  idle: { label: "Idle", tone: "neutral", marker: "ring" },
};

const statusBadgeVariants = cva(
  "inline-flex h-6 w-fit shrink-0 items-center gap-1.5 rounded-full border px-2 text-xs font-medium whitespace-nowrap",
  {
    variants: {
      tone: {
        neutral: "border-border bg-secondary text-muted-foreground",
        accent: "border-primary/25 bg-primary/10 text-primary",
        success: "border-green/25 bg-green-tint text-green",
        warning: "border-orange/25 bg-orange-tint text-orange",
        danger: "border-red/25 bg-red-tint text-red",
      },
      size: {
        sm: "h-5 px-1.5 text-xs",
        md: "h-6 px-2 text-xs",
      },
    },
    defaultVariants: { tone: "neutral", size: "md" },
  },
);

export function statusBadgeMeta(status: StatusBadgeStatus): StatusBadgeMeta {
  return statusMeta[status];
}

export function StatusBadge({
  status,
  label,
  tone,
  size,
  className,
  ...props
}: React.ComponentProps<"span"> &
  VariantProps<typeof statusBadgeVariants> & {
    status: StatusBadgeStatus;
    label?: string;
  }) {
  const meta = statusMeta[status];
  const marker = {
    ring: { className: "size-1.5 rounded-full border border-current", glyph: "" },
    dot: { className: "size-1.5 rounded-full bg-current", glyph: "" },
    check: { className: "text-xs leading-none", glyph: "✓" },
    dash: { className: "text-xs leading-none", glyph: "–" },
    cross: { className: "text-xs leading-none", glyph: "×" },
    alert: { className: "text-xs leading-none font-bold", glyph: "!" },
  }[meta.marker];

  return (
    <span
      data-slot="status-badge"
      data-status={status}
      data-tone={tone ?? meta.tone}
      className={cn(statusBadgeVariants({ tone: tone ?? meta.tone, size }), className)}
      {...props}
    >
      <span
        aria-hidden
        className={cn("inline-flex size-3 shrink-0 items-center justify-center", marker.className)}
      >
        {marker.glyph}
      </span>
      <span>{label ?? meta.label}</span>
    </span>
  );
}

export { statusBadgeVariants };
