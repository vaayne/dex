import { useState, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import type { PluginConfig } from "../../api/generated/types.gen";
import { AdaptiveOverlay } from "../dialog";
import { Failure } from "../feedback";
import { Field, Input } from "../form";
import { Button } from "../ui/button";
import { Textarea } from "../ui/textarea";

export function PluginSecretDialog({
  secret,
  close,
  save,
}: {
  secret: string;
  close: () => void;
  save: (value: string) => Promise<void>;
}) {
  const [value, setValue] = useState("");
  const mutation = useMutation({ mutationFn: save, onSuccess: close });

  return (
    <PluginEditDialog
      title={`Set ${secret}`}
      description="Save an empty value to clear this secret."
      label="Save secret"
      pending={mutation.isPending}
      error={mutation.error}
      onClose={close}
      onSave={() => mutation.mutate(value)}
    >
      <Field label="Secret value">
        {({ id }) => (
          <Input
            id={id}
            type="password"
            autoComplete="new-password"
            value={value}
            onChange={(event) => setValue(event.target.value)}
          />
        )}
      </Field>
    </PluginEditDialog>
  );
}

export function PluginEditDialog({
  title,
  description,
  label,
  pending,
  disabled,
  error,
  onClose,
  onSave,
  children,
}: {
  title: string;
  description?: string;
  label: string;
  pending: boolean;
  disabled?: boolean;
  error?: unknown;
  onClose: () => void;
  onSave: () => void;
  children: ReactNode;
}) {
  return (
    <AdaptiveOverlay
      title={title}
      description={description}
      pending={pending}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" disabled={pending} onClick={onClose}>
            Cancel
          </Button>
          <Button disabled={pending || disabled} onClick={onSave}>
            {pending ? "Please wait…" : label}
          </Button>
        </>
      }
    >
      {children}
      {error ? <Failure title="Could not save" error={error} /> : null}
    </AdaptiveOverlay>
  );
}

export function ConfigField({
  value,
  change,
  hint,
}: {
  value: string;
  change: (value: string) => void;
  hint: string;
}) {
  return (
    <Field label="Config (JSON)" hint={hint}>
      {({ id, describedBy }) => (
        <Textarea
          id={id}
          aria-describedby={describedBy}
          rows={5}
          className="font-mono text-xs"
          value={value}
          onChange={(event) => change(event.target.value)}
        />
      )}
    </Field>
  );
}

export function parseConfig(text: string): PluginConfig {
  const config: unknown = JSON.parse(text);

  // eslint-disable-next-line anti-slop/no-runtime-typeof
  if (typeof config !== "object" || config === null || Array.isArray(config))
    throw new Error("Config must be a JSON object.");

  // SAFETY: PluginConfig is an object with arbitrary JSON values.
  return config as PluginConfig;
}

export function ConfigSchema({ schema }: { schema: unknown }) {
  return (
    <details className="rounded-lg border border-border p-3 text-sm">
      <summary className="cursor-pointer font-medium">Config schema</summary>
      <pre className="mt-2 overflow-auto text-xs text-muted-foreground">
        {JSON.stringify(schema, null, 2)}
      </pre>
    </details>
  );
}
