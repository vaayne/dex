import { useId, type ReactNode, type SelectHTMLAttributes } from "react";
import { Button } from "./ui/button";
import { Input, fieldClass } from "./ui/input";
import { Textarea } from "./ui/textarea";
import { SegmentedControl } from "./segmented-control";
import { cn } from "../lib/utils";

export { Input, Textarea };

export function Select({ className, ...props }: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select {...props} data-slot="select" className={cn(fieldClass, "h-9 appearance-auto pr-2", className)} />
  );
}

type FieldIds = { id: string; describedBy: string | undefined; invalid: boolean };

export function Field({
  id: providedId,
  label,
  hint,
  error,
  children,
}: {
  id?: string;
  label: ReactNode;
  hint?: ReactNode;
  error?: string;
  children: (ids: FieldIds) => ReactNode;
}) {
  const generatedId = useId();
  const id = providedId ?? generatedId;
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
      <SegmentedControl
        roving
        label={label}
        value={value}
        onChange={onChange}
        options={options.map((option) => ({ id: option.value, label: option.label }))}
        className="w-full"
      />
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
