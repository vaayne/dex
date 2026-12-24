import { ToggleGroup, ToggleGroupItem } from "./ui/toggle-group";
import { cn } from "../lib/utils";

const track = "inline-flex flex-wrap items-center gap-x-0.5 gap-y-4 rounded-lg bg-muted p-0.5";

const segment =
  "dex-hit relative inline-flex h-7 min-w-11 items-center justify-center gap-1.5 rounded-md px-2.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring aria-pressed:bg-card aria-pressed:text-foreground";

export function SegmentedControl<T extends string>({
  label,
  options,
  value,
  onChange,
  className,
  roving = false,
}: {
  label: string;
  options: readonly { id: T; label: string; tone?: "neutral" | "attention" }[];
  value: T;
  onChange: (next: T) => void;
  className?: string;
  roving?: boolean;
}) {
  const classes = cn(track, className);

  if (roving) {
    return (
      <ToggleGroup
        aria-label={label}
        value={[value]}
        onValueChange={(next) => {
          const choice = options.find((option) => option.id === next[0]);

          if (choice) onChange(choice.id);
        }}
        className={classes}
      >
        {options.map((option) => (
          <ToggleGroupItem key={option.id} value={option.id} className={cn(segment, "flex-1")}>
            {option.label}
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
    );
  }

  return (
    <div role="group" aria-label={label} className={classes}>
      {options.map((option) => (
        <button
          type="button"
          key={option.id}
          aria-pressed={value === option.id}
          onClick={() => onChange(option.id)}
          className={segment}
        >
          {option.tone === "attention" ? (
            <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-orange-solid" />
          ) : null}
          <span>{option.label}</span>
        </button>
      ))}
    </div>
  );
}
