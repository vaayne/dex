import { useId, type FormEvent } from "react";
import type { AcpField, AcpInteraction, AcpInteractionAnswer } from "../../api/generated/types.gen";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { Label } from "../ui/label";

type Answer = Omit<AcpInteractionAnswer, "interactionId">;

const permissionLabels = {
  allow_once: "Allow once",
  allow_always: "Always allow",
  reject_once: "Reject once",
  reject_always: "Always reject",
} satisfies Record<NonNullable<AcpInteraction["options"]>[number]["kind"], string>;

function linkTarget(raw: string | undefined) {
  if (!raw || !/^https?:\/\//.test(raw) || /[\s\\]/.test(raw)) return;

  try {
    const url = new URL(raw);

    if (url.hostname && !url.username && !url.password && ["http:", "https:"].includes(url.protocol))
      return url;
  } catch {
    return;
  }
}

function fieldAnswer(field: AcpField, values: FormData, name: string) {
  const value = String(values.get(name) ?? "");

  if (field.type === "array") {
    const selected = values.getAll(name).map((index) => field.choices?.[Number(index)]?.value);

    return selected.length || field.required ? selected : undefined;
  }

  if (field.choices) return value === "" ? undefined : field.choices[Number(value)]?.value;

  if (field.type === "boolean") return value === "" ? undefined : value === "true";

  if (field.type === "number" || field.type === "integer") return value === "" ? undefined : Number(value);

  return field.required || value !== "" ? value : undefined;
}

function FormField({ field, name, id }: { field: AcpField; name: string; id: string }) {
  if (field.type === "array")
    return (
      <fieldset className="space-y-1">
        <legend className="text-sm font-medium">{field.label}</legend>
        {field.description ? <p className="text-xs text-muted-foreground">{field.description}</p> : null}
        {field.choices?.map((choice, index) => (
          <label key={choice.value} className="flex items-center gap-2 text-sm">
            <input type="checkbox" name={name} value={index} className="accent-primary" />
            {choice.label}
          </label>
        ))}
      </fieldset>
    );

  const numeric = field.type === "number" || field.type === "integer";

  return (
    <div className="space-y-1">
      <Label htmlFor={id}>{field.label}</Label>
      {field.description ? <p className="text-xs text-muted-foreground">{field.description}</p> : null}
      {field.choices || field.type === "boolean" ? (
        <select
          id={id}
          name={name}
          required={field.required}
          className="w-full rounded-md border border-input bg-background px-2 py-1 text-sm"
        >
          <option value="">Choose an option</option>
          {field.type === "boolean" ? (
            <>
              <option value="true">Yes</option>
              <option value="false">No</option>
            </>
          ) : null}
          {field.choices?.map((choice, index) => (
            <option key={choice.value} value={index}>
              {choice.label}
            </option>
          ))}
        </select>
      ) : (
        <Input
          id={id}
          name={name}
          type={numeric ? "number" : "text"}
          step={field.type === "integer" ? 1 : "any"}
          min={field.minimum}
          max={field.maximum}
          minLength={field.minLength}
          maxLength={field.maxLength}
          required={field.required && (numeric || !!field.minLength)}
        />
      )}
    </div>
  );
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
  const id = useId();
  const link = interaction.kind === "url" ? linkTarget(interaction.url) : undefined;

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();

    const values = new FormData(event.currentTarget);

    const entries = (interaction.fields ?? []).flatMap((field, index) => {
      const value = fieldAnswer(field, values, String(index));

      return value === undefined ? [] : [[field.name, value]];
    });

    respond({ action: "accept", answers: Object.fromEntries(entries) });
  }

  return (
    <section aria-label="CLI interaction" className="mb-3 space-y-3 rounded-lg border bg-card p-3">
      <div>
        <p className="text-xs text-muted-foreground">{interaction.cli}</p>
        <p className="text-sm font-medium [overflow-wrap:anywhere]">{interaction.title}</p>
        {interaction.detail ? (
          <p className="mt-1 max-h-24 overflow-y-auto text-sm whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
            {interaction.detail}
          </p>
        ) : null}
      </div>
      {interaction.kind === "permission" ? (
        <div className="flex flex-wrap gap-2">
          {interaction.options?.map((option) => (
            <Button
              key={option.optionId}
              size="sm"
              variant={option.kind.startsWith("reject_") ? "outline" : "default"}
              disabled={pending}
              onClick={() => respond({ action: "select", optionId: option.optionId })}
            >
              <span>{permissionLabels[option.kind]}</span>
              <bdi className="max-w-40 truncate">{option.name}</bdi>
            </Button>
          ))}
          <Button size="sm" variant="ghost" disabled={pending} onClick={() => respond({ action: "cancel" })}>
            Cancel
          </Button>
        </div>
      ) : interaction.kind === "form" ? (
        <form onSubmit={submit}>
          <fieldset disabled={pending} className="space-y-3">
            <div className="max-h-48 space-y-3 overflow-y-auto p-1">
              {interaction.fields?.map((field, index) => (
                <FormField field={field} key={field.name} name={String(index)} id={`${id}-${index}`} />
              ))}
            </div>
            <div className="flex flex-wrap gap-2">
              <Button type="submit" size="sm">
                Submit
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => respond({ action: "decline" })}
              >
                Decline
              </Button>
            </div>
          </fieldset>
        </form>
      ) : (
        <>
          {link ? (
            <div className="space-y-1">
              <p className="text-sm [overflow-wrap:anywhere]">Target: {link.host}</p>
              <p className="font-mono text-xs break-all text-muted-foreground">{link.href}</p>
            </div>
          ) : null}
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              disabled={pending || !link}
              onClick={() => {
                if (!link) return;
                window.open(link.href, "_blank", "noopener,noreferrer");
                respond({ action: "accept" });
              }}
            >
              Open link &amp; continue
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={pending}
              onClick={() => respond({ action: "decline" })}
            >
              Decline
            </Button>
          </div>
        </>
      )}
      {error ? (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      ) : null}
    </section>
  );
}
