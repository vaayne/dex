import { useId, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Failure } from "./feedback";
import { Input } from "./form";
import { Button } from "./ui/button";

function tokens(count: number) {
  return count.toLocaleString() + " tokens";
}

export function ContextWindowRow({
  value,
  global,
  globalLimit,
  capacity,
  cli,
  save,
}: {
  value?: number;
  global: boolean;
  globalLimit?: number;
  capacity?: number;
  cli: boolean;
  save: (value: number | null) => Promise<void>;
}) {
  const id = useId();
  const edit = useRef<HTMLButtonElement>(null);
  const [draft, setDraft] = useState<string | null>(null);
  const changed = Boolean(draft) && Number(draft) !== value;
  const limit = value ?? globalLimit;
  const source = !global && value !== undefined ? "Bot override" : "Global limit";
  const effective = capacity && !cli ? Math.min(limit ?? capacity, capacity) : undefined;

  function close() {
    setDraft(null);
    requestAnimationFrame(() => edit.current?.focus());
  }

  const mutation = useMutation({ mutationFn: save, onSuccess: close });

  return (
    <div className="border-t border-border px-4 py-3.5">
      <div className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3">
        <p className="text-sm font-medium text-foreground">API context window</p>
        <div
          id={id}
          className="col-span-2 mt-0.5 space-y-0.5 sm:col-span-1 sm:row-start-2 text-xs text-muted-foreground"
          aria-live="polite"
        >
          <p>{limit === undefined ? "Model default" : source + " · " + tokens(limit)}</p>
          {global ? <p>Applies to bots without an override.</p> : null}
          {cli ? (
            <p>The primary CLI manages its own context. This limit still applies to API models.</p>
          ) : effective ? (
            <p>
              {global ? "With default model" : "Effective"} · {tokens(effective)}
              {limit && limit > effective ? " (model capacity)" : ""}
            </p>
          ) : null}
        </div>
        {draft === null ? (
          <Button
            ref={edit}
            className="col-start-2 row-start-1 sm:row-span-2"
            variant="secondary"
            onClick={() => {
              mutation.reset();
              setDraft(value?.toString() ?? "");
            }}
          >
            Edit context
          </Button>
        ) : null}
      </div>
      {draft !== null ? (
        <form
          className="mt-3 flex flex-wrap items-center gap-2"
          onKeyDown={(event) => {
            if (event.key === "Escape" && !mutation.isPending) {
              event.preventDefault();
              event.stopPropagation();
              close();
            }
          }}
          onSubmit={(event) => {
            event.preventDefault();

            if (!mutation.isPending && changed) mutation.mutate(Number(draft));
          }}
        >
          <label className="flex items-center gap-2 text-sm text-muted-foreground">
            <Input
              autoFocus
              required
              aria-label="API model context window"
              type="number"
              min={1}
              max={2147483647}
              step={1}
              inputMode="numeric"
              value={draft}
              aria-describedby={id}
              aria-invalid={mutation.isError}
              disabled={mutation.isPending}
              className="w-36"
              onChange={(event) => setDraft(event.target.value)}
            />
            tokens
          </label>
          {changed ? (
            <Button
              type="submit"
              variant="accent"
              aria-label="Save context window"
              disabled={mutation.isPending}
            >
              {mutation.isPending ? "Saving…" : "Save"}
            </Button>
          ) : null}
          <Button type="button" variant="secondary" disabled={mutation.isPending} onClick={close}>
            Cancel
          </Button>
          {value !== undefined ? (
            <Button
              type="button"
              variant="ghost"
              disabled={mutation.isPending}
              onClick={() => mutation.mutate(null)}
            >
              {global ? "Use model default" : "Follow global"}
            </Button>
          ) : null}
          {mutation.isError ? <Failure title="Could not save context window" error={mutation.error} /> : null}
        </form>
      ) : null}
    </div>
  );
}
