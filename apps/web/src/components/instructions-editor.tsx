import type { InstructionDraft } from "../lib/app-state";
import { useId } from "react";
import { instructionsLimit, useInstructions } from "../lib/instructions";
import { Textarea } from "./form";
import { Button } from "./ui/button";
import { Failure, Spinner } from "./feedback";

export function InstructionsEditorView({
  label = "Instructions",
  hint,
  value,
  limit,
  dirty,
  dirtyNotice = "Unsaved draft. Runs use the saved instructions until you save.",
  saving,
  error,
  onChange,
  onDiscard,
  onSave,
}: {
  label?: string;
  hint: string;
  value: string;
  limit: number;
  dirty: boolean;
  dirtyNotice?: string;
  saving: boolean;
  error?: unknown;
  onChange: (next: string) => void;
  onDiscard: () => void;
  onSave: () => void;
}) {
  const status = useId();

  return (
    <>
      <label className="block space-y-1 p-2 text-sm dex-touch:text-dex-body">
        <span className="flex items-center justify-between gap-2 font-medium">
          {label}
          <span className="font-mono text-xs text-muted-foreground tabular-nums">
            {value.length.toLocaleString()} / {limit.toLocaleString()}
          </span>
        </span>
        <span id={status + "hint"} className="block text-xs text-muted-foreground">
          {hint}
        </span>
        <Textarea
          aria-label={label}
          aria-describedby={status + "hint " + status}
          rows={8}
          value={value}
          maxLength={limit}
          onChange={(e) => onChange(e.target.value)}
          className="rounded-lg font-sans text-sm leading-relaxed shadow-none focus:shadow-none"
        />
      </label>
      <div className="flex flex-wrap items-center gap-2 border-t border-border px-3 py-2">
        <span id={status} aria-live="polite" className="min-w-0 text-xs text-muted-foreground">
          {dirty ? dirtyNotice : null}
        </span>
        <span className="flex-1" />
        <Button
          type="button"
          size="xs"
          variant="ghost"
          aria-label="Discard draft"
          disabled={!dirty || saving}
          className="max-sm:min-h-11 pointer-coarse:min-h-11"
          onClick={onDiscard}
        >
          Discard
        </Button>
        <Button
          type="button"
          size="xs"
          variant="default"
          aria-label={`Save ${label.toLowerCase()}`}
          disabled={!dirty || saving}
          className="max-sm:min-h-11 pointer-coarse:min-h-11"
          onClick={onSave}
        >
          {saving ? <Spinner className="border-primary-foreground/30 border-t-primary-foreground" /> : null}
          {saving ? "Saving" : "Save"}
        </Button>
      </div>
      {error ? (
        <div className="border-t border-border p-3">
          <Failure title="Instructions not saved. Your draft is kept." error={error} />
        </div>
      ) : null}
    </>
  );
}

export function InstructionsEditor({ saved }: { saved: InstructionDraft }) {
  const { text, changes, dirty, edit, setDraft, save } = useInstructions(saved);
  const value = text.instructions ?? "";
  const limit = Math.max(instructionsLimit, (saved.instructions ?? "").length);

  return (
    <InstructionsEditorView
      hint="All sessions of this Bot, including Main, children, Tasks, and Automation. Dreams use only privacy and language preferences."
      value={value}
      limit={limit}
      dirty={dirty}
      saving={save.isPending}
      error={save.isError ? save.error : undefined}
      onChange={edit}
      onDiscard={() => {
        save.reset();
        setDraft(null);
      }}
      onSave={() => save.mutate(changes)}
    />
  );
}
