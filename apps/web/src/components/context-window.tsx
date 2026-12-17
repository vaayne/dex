import { useId, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Failure } from "./feedback";
import { Input } from "./form";
import { Button } from "./ui/button";
import { cn } from "../lib/utils";

export function ContextWindowRow({
  value,
  placeholder,
  hint,
  save,
  className,
}: {
  value?: number;
  placeholder: string;
  hint: string;
  save: (value: number | null) => Promise<void>;
  className?: string;
}) {
  const id = useId();
  const [draft, setDraft] = useState<string | null>(null);
  const stored = value?.toString() ?? "";
  const text = draft ?? stored;
  const mutation = useMutation({ mutationFn: save, onSuccess: () => setDraft(null) });

  return (
    <form
      className={cn("px-4 py-3.5", className)}
      onSubmit={(event) => {
        event.preventDefault();

        if (text !== stored && !mutation.isPending) mutation.mutate(text ? Number(text) : null);
      }}
    >
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0 flex-1">
          <label htmlFor={id} className="text-sm font-medium text-foreground">
            API model context window
          </label>
          <p id={`${id}-hint`} className="mt-0.5 text-xs text-muted-foreground">
            {hint} Local CLIs manage their own context.
          </p>
        </div>
        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <Input
            id={id}
            type="number"
            min={1}
            max={2147483647}
            step={1}
            inputMode="numeric"
            value={text}
            placeholder={placeholder}
            aria-describedby={`${id}-hint`}
            aria-invalid={mutation.isError}
            disabled={mutation.isPending}
            className="w-full sm:w-48"
            onChange={(event) => setDraft(event.target.value)}
          />
          {/* Show Save only for an unsaved change, so the row never holds a disabled button. */}
          {mutation.isPending || text !== stored ? (
            <Button
              type="submit"
              variant="secondary"
              aria-label="Save context window"
              disabled={mutation.isPending}
            >
              {mutation.isPending ? "Saving…" : "Save"}
            </Button>
          ) : null}
        </div>
      </div>
      {mutation.isError ? (
        <div className="mt-3">
          <Failure title="Could not save context window" error={mutation.error} />
        </div>
      ) : null}
    </form>
  );
}
