import { useState, type ReactNode, type Ref } from "react";
import { Check, Copy, Search, X } from "lucide-react";
import { Input } from "../form";
import { Panel } from "../page";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { cn } from "../../lib/utils";

export function WorkbenchSearch({
  id,
  label,
  placeholder,
  value,
  onChange,
  inputRef,
  className,
}: {
  id: string;
  label: string;
  placeholder: string;
  value: string;
  onChange: (value: string) => void;
  inputRef?: Ref<HTMLInputElement>;
  className?: string;
}) {
  return (
    <div className={cn("relative w-full", className)}>
      <Search
        className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground"
        aria-hidden
      />
      <Input
        ref={inputRef}
        id={id}
        aria-label={label}
        type="search"
        value={value}
        maxLength={200}
        placeholder={placeholder}
        className={cn(
          "h-10 rounded-xl border-border bg-card pl-[calc(2rem_+_4px)] sm:bg-sidebar dark:sm:bg-background max-sm:min-h-11 pointer-coarse:min-h-11 focus-visible:ring-1 focus-visible:ring-ring",
          value ? "pr-10" : "",
        )}
        onChange={(event) => onChange(event.target.value)}
      />
      {value ? (
        <button
          type="button"
          aria-label={`Clear ${label.toLowerCase()}`}
          onClick={() => onChange("")}
          className="absolute top-1/2 right-2 flex size-6 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
        >
          <X className="size-3.5" aria-hidden />
        </button>
      ) : null}
    </div>
  );
}

export function WorkbenchFilterPills<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: readonly { id: T; label: string; tone?: "neutral" | "attention" }[];
  value: T;
  onChange: (next: T) => void;
}) {
  return (
    <div role="group" aria-label={label} className="flex flex-wrap gap-2">
      {options.map((pill) => (
        <button
          key={pill.id}
          type="button"
          aria-pressed={value === pill.id}
          onClick={() => onChange(pill.id)}
          className="inline-flex min-h-8 max-sm:min-h-10 pointer-coarse:min-h-10 items-center gap-1.5 rounded-full border border-border bg-transparent px-3.5 text-xs font-medium text-muted-foreground transition-colors hover:bg-muted/50 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring aria-pressed:border-foreground/15 aria-pressed:bg-foreground aria-pressed:font-medium aria-pressed:text-background"
        >
          {pill.tone === "attention" ? (
            <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-orange-solid" />
          ) : null}
          <span>{pill.label}</span>
        </button>
      ))}
    </div>
  );
}

export function SegmentedControl<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: readonly { id: T; label: string }[];
  value: T;
  onChange: (next: T) => void;
}) {
  return (
    <div
      role="group"
      aria-label={label}
      className="inline-flex items-center gap-0.5 rounded-lg bg-muted p-0.5"
    >
      {options.map((option) => (
        <button
          key={option.id}
          type="button"
          aria-pressed={value === option.id}
          onClick={() => onChange(option.id)}
          className="inline-flex h-6 items-center justify-center rounded-md px-2.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring aria-pressed:bg-card aria-pressed:text-foreground"
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

export function DrawerCard({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <div className={cn("overflow-hidden rounded-xl border border-border bg-card", className)}>{children}</div>
  );
}

export function AttentionBanner({
  tone = "negative",
  label,
  title,
  description,
  action,
}: {
  tone?: "negative" | "notice";
  label: string;
  title: string;
  description: string;
  action?: ReactNode;
}) {
  const negative = tone === "negative";

  return (
    <section
      aria-label={label}
      className={cn(
        "flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border px-4 py-3",
        negative ? "bg-red-tint" : "bg-orange-tint",
      )}
    >
      <div className="min-w-0 flex-1 space-y-0.5">
        <div className="flex items-center gap-2">
          <span
            aria-hidden
            className={cn("size-2 shrink-0 rounded-full", negative ? "bg-red-solid" : "bg-orange-solid")}
          />
          <p className={cn("text-sm font-medium", negative ? "text-red" : "text-orange")}>{title}</p>
        </div>
        <p className="text-xs text-foreground/80">{description}</p>
      </div>
      {action ? <div className="shrink-0">{action}</div> : null}
    </section>
  );
}

export function WorkbenchEmpty({
  icon,
  title,
  description,
  action,
}: {
  icon: ReactNode;
  title: string;
  description: ReactNode;
  action?: ReactNode;
}) {
  return (
    <Panel className="px-5 py-6">
      <div className="flex flex-col items-start gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex min-w-0 items-start gap-3">
          <span
            aria-hidden
            className="flex size-10 shrink-0 items-center justify-center rounded-lg border border-border bg-muted/40 text-muted-foreground"
          >
            {icon}
          </span>
          <div className="min-w-0 space-y-1">
            <h3 className="text-sm font-medium text-foreground">{title}</h3>
            <div className="text-xs leading-relaxed text-muted-foreground">{description}</div>
          </div>
        </div>
        {action ? <div className="shrink-0">{action}</div> : null}
      </div>
    </Panel>
  );
}

export function ScopeBadge({
  scope,
  overrides,
  overriddenByBot,
}: {
  scope: "dex" | "agent" | "project";
  overrides?: boolean;
  overriddenByBot?: boolean;
}) {
  const label = overriddenByBot
    ? "Overridden by bot"
    : overrides
      ? "Overrides shared"
      : scope === "dex"
        ? "Shared"
        : scope === "agent"
          ? "Bot"
          : "Project";

  return (
    <Badge
      variant={overrides || overriddenByBot ? "outline" : "secondary"}
      className="h-5 border border-border/80 px-2 text-xs font-medium"
    >
      {label}
    </Badge>
  );
}

export function CopyChip({
  value,
  label,
  ariaLabel,
  className,
}: {
  value: string;
  label?: string;
  ariaLabel?: string;
  className?: string;
}) {
  const [copied, setCopied] = useState(false);

  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      setCopied(false);
    }
  }

  return (
    <span
      className={cn(
        "inline-flex max-w-full items-center gap-1 rounded-lg border border-border/80 bg-muted/40 py-0.5 pr-1 pl-2 sm:gap-1.5 sm:pl-2.5",
        className,
      )}
    >
      <code
        aria-label={ariaLabel}
        className="min-w-0 select-all font-mono text-xs text-foreground [overflow-wrap:anywhere]"
      >
        {label ?? value}
      </code>
      <Button
        type="button"
        size="xs"
        variant="ghost"
        aria-label={copied ? "Copied" : `Copy ${ariaLabel ?? value}`}
        className="size-6 shrink-0 rounded-md p-0 max-sm:size-8 pointer-coarse:size-8"
        onClick={() => void copy()}
      >
        {copied ? (
          <Check className="size-3.5 text-green" aria-hidden />
        ) : (
          <Copy className="size-3.5 text-muted-foreground" aria-hidden />
        )}
      </Button>
    </span>
  );
}

export const workbenchIconTile =
  "flex size-9 shrink-0 items-center justify-center rounded-lg border border-border bg-muted/40 text-foreground";
