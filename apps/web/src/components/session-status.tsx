import {
  Archive,
  Circle,
  CircleCheck,
  CircleDashed,
  CircleX,
  LoaderCircle,
  MessageCircleQuestionMark,
  TriangleExclamationPoint,
  Unplug,
  type LucideIcon,
} from "lucide-react";
import type { SessionState } from "../lib/sessions";
import { cn } from "../lib/utils";

// Each state has its own shape, so a row reads without color. Only Running moves.
const icons: Record<SessionState, { icon: LucideIcon; className: string }> = {
  attention: { icon: MessageCircleQuestionMark, className: "text-orange" },
  running: { icon: LoaderCircle, className: "text-primary motion-safe:animate-spin" },
  stalled: { icon: TriangleExclamationPoint, className: "text-orange" },
  queued: { icon: CircleDashed, className: "text-muted-foreground" },
  offline: { icon: Unplug, className: "text-muted-foreground" },
  done: { icon: CircleCheck, className: "text-green" },
  failed: { icon: CircleX, className: "text-red" },
  idle: { icon: Circle, className: "text-muted-foreground" },
  archived: { icon: Archive, className: "text-muted-foreground" },
};

export function SessionStatusIcon({ state, className }: { state: SessionState; className?: string }) {
  const { icon: Icon, className: tone } = icons[state];

  return <Icon aria-hidden size={14} className={cn("shrink-0", tone, className)} />;
}
