import {
  useId,
  type ComponentPropsWithRef,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
} from "react";
import { Button } from "./ui/button";
import { ToggleGroup, ToggleGroupItem } from "./ui/toggle-group";
import { cn } from "../lib/utils";

const fieldClass =
  "w-full rounded-dex-field border border-input bg-background px-3 text-sm text-foreground outline-none transition-[border-color,box-shadow,background-color] placeholder:text-muted-foreground hover:border-ring/50 focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30 disabled:opacity-60 aria-invalid:border-destructive aria-invalid:ring-2 aria-invalid:ring-destructive/20";

export function Input({ className, ...props }: ComponentPropsWithRef<"input">) {
  return <input {...props} className={cn(fieldClass, "h-9", className)} />;
}

export function Textarea({ className, ...props }: TextareaHTMLAttributes<HTMLTextAreaElement>) {
  return <textarea {...props} className={cn(fieldClass, "block resize-y py-2 leading-6", className)} />;
}

export function Select({ className, ...props }: SelectHTMLAttributes<HTMLSelectElement>) {
  return <select {...props} className={cn(fieldClass, "h-9 appearance-auto pr-2", className)} />;
}

type FieldIds = { id: string; describedBy: string | undefined; invalid: boolean };

export function Field({
  label,
  hint,
  error,
  children,
}: {
  label: ReactNode;
  hint?: ReactNode;
  error?: string;
  children: (ids: FieldIds) => ReactNode;
}) {
  const id = useId();
  const hintId = `${id}-hint`;
  const errorId = `${id}-error`;
  const describedBy = [hint ? hintId : "", error ? errorId : ""].filter(Boolean).join(" ") || undefined;

  return (
    <div className="flex flex-col gap-1.5">
      <label htmlFor={id} className="text-xs font-medium text-foreground">
        {label}
      </label>
      {children({ id, describedBy, invalid: !!error })}
      {hint ? (
        <p id={hintId} className="text-xs text-muted-foreground">
          {hint}
        </p>
      ) : null}
      {error ? (
        <p id={errorId} className="text-xs text-red">
          {error}
        </p>
      ) : null}
    </div>
  );
}

/**
 * A choice of one option in a form. It looks like the upstream SegmentedControl, but uses radio
 * inputs, so the choice has form semantics and arrow keys move between the options.
 */
export function RadioSegments<T extends string>({
  label,
  options,
  value,
  onChange,
  className,
}: {
  label: string;
  options: readonly { value: T; label: string }[];
  value: T;
  onChange: (value: T) => void;
  className?: string;
}) {
  return (
    <fieldset className={cn("min-w-0", className)}>
      <legend className="sr-only">{label}</legend>
      <ToggleGroup
        value={[value]}
        // SAFETY: ToggleGroup values come from the readonly options list above.
        onValueChange={(next) => next[0] && onChange(next[0] as T)}
        className="h-8 w-full rounded-full bg-border/60 p-0.5"
      >
        {options.map((option) => (
          <ToggleGroupItem
            key={option.value}
            value={option.value}
            aria-label={option.label}
            // The stock pressed color matches the track, so the chosen segment is raised instead.
            className="h-7 flex-1 rounded-full px-3 text-sm text-muted-foreground hover:bg-transparent hover:text-muted-foreground aria-pressed:bg-card aria-pressed:text-foreground aria-pressed:ring-1 aria-pressed:ring-border"
          >
            {option.label}
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
    </fieldset>
  );
}

/** A saved credential: the value stays hidden, and a button opens a field to replace it. */
export function SavedSecret({
  label,
  text,
  hint,
  action,
  onReplace,
}: {
  label: string;
  text: string;
  hint: string;
  action: string;
  onReplace: () => void;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <span className="text-xs font-medium text-foreground">{label}</span>
      <div className="flex items-center justify-between gap-3 rounded-dex-field bg-muted px-3 py-2">
        <span className="text-sm text-muted-foreground">{text}</span>
        <Button type="button" size="xs" variant="secondary" onClick={onReplace}>
          {action}
        </Button>
      </div>
      <p className="text-xs text-muted-foreground">{hint}</p>
    </div>
  );
}
