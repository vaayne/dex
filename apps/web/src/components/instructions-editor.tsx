import type { InstructionDraft } from "../lib/app-state";
import { useId } from "react";
import { instructionsLimit, useInstructions } from "../lib/instructions";
import { Textarea } from "./form";
import { Button } from "./ui/button";
import { Failure, Spinner } from "./feedback";

const fields = [
  ["instructions", "Shared", "All sessions. Dreams use only privacy and language preferences."],
  ["mainInstructions", "Main", "Added to Shared in Main, including scheduled runs in Main."],
  [
    "workInstructions",
    "Work",
    "Added to Shared in other sessions, including children, Tasks and separate Automation sessions.",
  ],
] as const;

export function InstructionsEditor({ saved }: { saved: InstructionDraft }) {
  const status = useId();
  const { text, changes, dirty, setDraft, save } = useInstructions(saved);

  return (
    <>
      {fields.map(([key, label, hint]) => (
        <label key={key} className="block space-y-1 p-2 text-sm dex-touch:text-dex-body">
          <span className="flex items-center justify-between gap-2 font-medium">
            {label}
            <span className="font-mono text-xs text-muted-foreground tabular-nums">
              {(text[key] ?? "").length.toLocaleString()} / {instructionsLimit.toLocaleString()}
            </span>
          </span>
          <span id={status + key} className="block text-xs text-muted-foreground">
            {hint}
          </span>
          <Textarea
            aria-label={label + " instructions"}
            aria-describedby={status + key + " " + status}
            rows={key === "instructions" ? 5 : 3}
            value={text[key] ?? ""}
            maxLength={instructionsLimit}
            onChange={(e) => setDraft({ ...changes, [key]: e.target.value })}
            className="rounded-lg font-sans text-sm leading-relaxed shadow-none focus:shadow-none"
          />
        </label>
      ))}
      <div className="flex flex-wrap items-center gap-2 border-t border-border px-3 py-2">
        <span id={status} aria-live="polite" className="min-w-0 text-xs text-muted-foreground">
          {dirty ? "Unsaved draft. Runs use the saved instructions until you save." : null}
        </span>
        <span className="flex-1" />
        <Button
          size="xs"
          variant="ghost"
          aria-label="Discard draft"
          disabled={!dirty || save.isPending}
          onClick={() => {
            save.reset();
            setDraft(null);
          }}
        >
          Discard
        </Button>
        <Button
          size="xs"
          variant="default"
          aria-label="Save instructions"
          disabled={!dirty || save.isPending}
          onClick={() => save.mutate(changes)}
        >
          {save.isPending ? (
            <Spinner className="border-primary-foreground/30 border-t-primary-foreground" />
          ) : null}
          {save.isPending ? "Saving" : "Save"}
        </Button>
      </div>
      {save.isError ? (
        <div className="border-t border-border p-3">
          <Failure title="Instructions not saved. Your draft is kept." error={save.error} />
        </div>
      ) : null}
    </>
  );
}
