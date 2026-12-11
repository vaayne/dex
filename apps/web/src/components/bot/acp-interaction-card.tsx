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
  pending,
  error,
  respond,
}: {
  interaction: AcpInteraction;
  pending: boolean;
  error?: string;
  respond: (answer: Answer) => void;
}) {
  return (
    <section aria-label="CLI permission" className="mb-3 space-y-3 rounded-lg border bg-card p-3">
      <div>
        <p className="text-xs text-muted-foreground">{interaction.cli} asks for permission</p>
        <p className="text-sm font-medium [overflow-wrap:anywhere]">{interaction.title}</p>
        {interaction.detail ? (
          <p className="mt-1 max-h-24 overflow-y-auto text-sm whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
            {interaction.detail}
          </p>
        ) : null}
      </div>
      <div className="flex flex-wrap gap-2 pointer-coarse:[&_button]:min-h-11 pointer-coarse:[&_button]:min-w-11">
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
    </section>
  );
}
