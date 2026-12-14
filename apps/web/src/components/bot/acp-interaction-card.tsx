import { useEffect, useRef } from "react";
import type { AcpInteraction, AcpInteractionAnswer } from "../../api/generated/types.gen";
import { Button } from "../ui/button";

type Answer = Omit<AcpInteractionAnswer, "interactionId">;

const permissionLabels = {
  allow_once: "Allow once",
  allow_always: "Always allow",
  reject_once: "Deny",
  reject_always: "Always deny",
} satisfies Record<AcpInteraction["options"][number]["kind"], string>;

type Option = AcpInteraction["options"][number];

/**
 * CLI option names usually repeat the kind ("Allow", "Deny"), so a button shows the kind label.
 * Only options that share a kind need their names to tell them apart.
 */
export function optionLabel(option: Option, options: Option[]) {
  const shared = options.filter((other) => other.kind === option.kind).length > 1;

  return shared ? option.name : permissionLabels[option.kind];
}

export function AcpInteractionCard({
  interaction,
  botName = "the bot",
  pending,
  autoFocus = false,
  stoppable = false,
  stopPending = false,
  composerRevealed = false,
  error,
  respond,
  onStop,
  onToggleComposer,
}: {
  interaction: AcpInteraction;
  botName?: string;
  pending: boolean;
  autoFocus?: boolean;
  stoppable?: boolean;
  stopPending?: boolean;
  composerRevealed?: boolean;
  error?: string;
  respond: (answer: Answer) => void;
  onStop?: () => void;
  onToggleComposer?: () => void;
}) {
  const cardRef = useRef<HTMLElement>(null);

  useEffect(() => {
    if (!autoFocus) return;

    const card = cardRef.current;

    if (!card || card.contains(document.activeElement)) return;

    card.focus({ preventScroll: true });
  }, [autoFocus]);

  return (
    <section
      ref={cardRef}
      tabIndex={-1}
      aria-label="CLI permission"
      className="overflow-hidden rounded-xl border border-border bg-card outline-none"
    >
      <div className="flex min-h-9 items-center gap-2.5 border-b border-border px-3.5 py-2">
        <span aria-hidden className="size-2 shrink-0 rounded-full bg-primary" />
        <span className="min-w-0 flex-1 text-xs font-semibold text-foreground">
          {interaction.cli} asks for permission
        </span>
        {stoppable && onStop ? (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={stopPending}
            onClick={onStop}
            className="shrink-0 text-muted-foreground hover:text-foreground max-sm:min-h-11 pointer-coarse:min-h-11"
          >
            Stop run
          </Button>
        ) : null}
      </div>
      <div className="space-y-3 p-3.5">
        <div>
          <p className="text-sm font-medium text-foreground [overflow-wrap:anywhere]">{interaction.title}</p>
          {interaction.detail ? (
            <pre className="mt-1.5 max-h-28 overflow-y-auto rounded-lg border border-border bg-background p-2.5 font-mono text-xs whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
              {interaction.detail}
            </pre>
          ) : null}
        </div>
        <div className="flex flex-wrap gap-2 max-sm:[&_button]:min-h-11 pointer-coarse:[&_button]:min-h-11 pointer-coarse:[&_button]:min-w-11">
          {interaction.options.map((option) => (
            <Button
              key={option.optionId}
              size="sm"
              variant={option.kind.startsWith("reject_") ? "outline" : "default"}
              disabled={pending}
              title={option.name}
              onClick={() => respond({ action: "select", optionId: option.optionId })}
            >
              <bdi className="max-w-48 truncate">{optionLabel(option, interaction.options)}</bdi>
            </Button>
          ))}
          <Button size="sm" variant="ghost" disabled={pending} onClick={() => respond({ action: "cancel" })}>
            Cancel
          </Button>
        </div>
        {error ? (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        ) : null}
      </div>
      {onToggleComposer ? (
        <div className="flex items-center justify-end border-t border-border px-3.5 py-1.5">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            onClick={onToggleComposer}
            className="text-muted-foreground hover:text-foreground max-sm:min-h-11 pointer-coarse:min-h-11"
          >
            {composerRevealed ? "Hide composer" : `Message ${botName} instead`}
          </Button>
        </div>
      ) : null}
    </section>
  );
}
