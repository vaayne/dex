import { createContext, useContext, useId, useState } from "react";
import { defineRegistry, useBoundProp, type ComponentRenderProps } from "@json-render/react";
import { AlertCircle, CheckCircle2, Info, TriangleAlert } from "lucide-react";
import { genUICatalog } from "../../lib/genui/catalog";
import { cn } from "../../lib/utils";
import { Field, Input as FormInput, Select as FormSelect, Textarea as FormTextarea } from "../form";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { Switch } from "../ui/switch";

export interface GenUIRuntimeState {
  streaming: boolean;
  submitting: boolean;
  submitted: boolean;
  interactive: boolean;
}

export const GenUIRuntimeContext = createContext<GenUIRuntimeState>({
  streaming: false,
  submitting: false,
  submitted: false,
  interactive: false,
});

const TabsValueContext = createContext<string>("");

const gapClasses = {
  sm: "gap-2",
  md: "gap-3",
  lg: "gap-4",
} as const;

const alignClasses = {
  start: "items-start",
  center: "items-center",
  end: "items-end",
  stretch: "items-stretch",
} as const;

const gridColumnClasses = {
  1: "grid-cols-1",
  2: "grid-cols-1 sm:grid-cols-2",
  3: "grid-cols-1 sm:grid-cols-3",
  4: "grid-cols-1 sm:grid-cols-2 lg:grid-cols-4",
} as const;

const textToneClasses = {
  default: "text-foreground",
  muted: "text-muted-foreground",
  success: "text-green",
  warning: "text-orange",
  danger: "text-red",
} as const;

const alertToneClasses = {
  info: "border-border bg-muted/60 text-foreground",
  success: "border-green/30 bg-green-tint text-foreground",
  warning: "border-orange/30 bg-orange-tint text-foreground",
  danger: "border-red/30 bg-red-tint text-foreground",
} as const;

const alertIconClasses = {
  info: "text-muted-foreground",
  success: "text-green",
  warning: "text-orange",
  danger: "text-red",
} as const;

const noopAction = async () => {};

export const { registry: genUIRegistry } = defineRegistry(genUICatalog, {
  components: {
    Card: ({ props, children }) => (
      <section className="flex flex-col gap-3 rounded-lg border border-border bg-card p-4 shadow-card">
        {props.title || props.description ? (
          <header className="flex flex-col gap-0.5">
            {props.title ? (
              <h3 className="text-sm leading-snug font-semibold text-foreground">{props.title}</h3>
            ) : null}
            {props.description ? (
              <p className="text-xs leading-relaxed text-muted-foreground">{props.description}</p>
            ) : null}
          </header>
        ) : null}
        {children ? <div className="flex flex-col gap-3">{children}</div> : null}
      </section>
    ),

    Stack: ({ props, children }) => {
      const direction = props.direction ?? "vertical";
      const gap = gapClasses[props.gap ?? "md"];
      const align = alignClasses[props.align ?? (direction === "horizontal" ? "center" : "stretch")];

      return (
        <div
          className={cn(
            "flex min-w-0",
            direction === "horizontal" ? "flex-row" : "flex-col",
            props.wrap && "flex-wrap",
            gap,
            align,
          )}
        >
          {children}
        </div>
      );
    },

    Grid: ({ props, children }) => {
      const columns = gridColumnClasses[props.columns ?? 2];
      const gap = gapClasses[props.gap ?? "md"];

      return <div className={cn("grid min-w-0", columns, gap)}>{children}</div>;
    },

    Tabs: ({ props, children, bindings }) => {
      const tabs = props.tabs ?? [];
      const fallback = props.defaultValue ?? tabs[0]?.value ?? "";
      const [boundValue, setBoundValue] = useBoundProp<string>(props.value ?? undefined, bindings?.value);
      const [localValue, setLocalValue] = useState(fallback);
      const active = bindings?.value ? (boundValue ?? fallback) : localValue;

      const select = (next: string) => {
        if (bindings?.value) {
          setBoundValue(next);
        } else {
          setLocalValue(next);
        }
      };

      return (
        <div className="flex min-w-0 flex-col gap-3">
          <div role="tablist" className="flex flex-wrap gap-1 rounded-lg bg-muted p-1">
            {tabs.map((tab) => {
              const selected = tab.value === active;

              return (
                <button
                  key={tab.value}
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  onClick={() => select(tab.value)}
                  className={cn(
                    "min-h-8 rounded-md px-3 py-1 text-xs font-medium transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring",
                    selected
                      ? "bg-card text-foreground shadow-card"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {tab.label}
                </button>
              );
            })}
          </div>
          <TabsValueContext.Provider value={active}>{children}</TabsValueContext.Provider>
        </div>
      );
    },

    TabPanel: ({ props, children }) => {
      const active = useContext(TabsValueContext);

      if (active && props.value !== active) return null;

      return (
        <div role="tabpanel" className="flex min-w-0 flex-col gap-3">
          {children}
        </div>
      );
    },

    Separator: () => <hr className="border-t border-border" />,

    Heading: ({ props }) => {
      const level = props.level ?? "h3";

      if (level === "h2") {
        return <h2 className="text-base leading-snug font-semibold text-foreground">{props.text}</h2>;
      }

      if (level === "h4") {
        return (
          <h4 className="text-xs leading-snug font-semibold tracking-wide text-muted-foreground uppercase">
            {props.text}
          </h4>
        );
      }

      return <h3 className="text-sm leading-snug font-semibold text-foreground">{props.text}</h3>;
    },

    Text: ({ props }) => (
      <p
        className={cn(
          "text-sm leading-relaxed whitespace-pre-line",
          textToneClasses[props.tone ?? "default"],
        )}
      >
        {props.text}
      </p>
    ),

    Badge: ({ props }) => {
      const tone = props.tone ?? "secondary";

      if (tone === "success") {
        return (
          <Badge variant="secondary" className="bg-green-tint text-green">
            {props.label}
          </Badge>
        );
      }

      if (tone === "warning") {
        return (
          <Badge variant="secondary" className="bg-orange-tint text-orange">
            {props.label}
          </Badge>
        );
      }

      if (tone === "danger") {
        return (
          <Badge variant="secondary" className="bg-red-tint text-red">
            {props.label}
          </Badge>
        );
      }

      return <Badge variant={tone}>{props.label}</Badge>;
    },

    Metric: ({ props }) => (
      <div className="flex min-w-0 flex-col gap-1 rounded-md border border-border bg-background/60 px-3.5 py-3">
        <span className="truncate text-xs font-medium text-muted-foreground">{props.label}</span>
        <span
          className={cn(
            "text-xl leading-tight font-semibold tracking-tight tabular-nums",
            textToneClasses[props.tone ?? "default"],
          )}
        >
          {props.value}
        </span>
        {props.detail ? (
          <span className="text-xs leading-snug text-muted-foreground">{props.detail}</span>
        ) : null}
      </div>
    ),

    Table: ({ props }) => {
      const columns = props.columns ?? [];
      const rows = props.rows ?? [];
      const seenKeys = new Map<string, number>();

      const keyedRows = rows.map((row) => {
        const base = columns.map((column) => String(row[column.key] ?? "")).join("\u001f");
        const count = seenKeys.get(base) ?? 0;

        seenKeys.set(base, count + 1);

        return { key: `${base}#${count}`, row };
      });

      return (
        <div className="min-w-0 overflow-x-auto rounded-md border border-border">
          <table className="w-full text-left text-sm">
            {props.caption ? (
              <caption className="border-b border-border bg-muted/40 px-3 py-1.5 text-left text-xs text-muted-foreground">
                {props.caption}
              </caption>
            ) : null}
            <thead>
              <tr className="border-b border-border bg-muted/60">
                {columns.map((column) => (
                  <th
                    key={column.key}
                    className={cn(
                      "px-3 py-2 text-xs font-medium whitespace-nowrap text-muted-foreground",
                      column.align === "right" && "text-right",
                    )}
                  >
                    {column.label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {keyedRows.length === 0 ? (
                <tr>
                  <td
                    colSpan={Math.max(columns.length, 1)}
                    className="px-3 py-4 text-center text-xs text-muted-foreground"
                  >
                    No rows
                  </td>
                </tr>
              ) : (
                keyedRows.map(({ key, row }) => (
                  <tr key={key} className="border-b border-border last:border-b-0 hover:bg-muted/30">
                    {columns.map((column) => {
                      const cell = row[column.key];

                      return (
                        <td
                          key={column.key}
                          className={cn(
                            "px-3 py-2 align-top text-foreground",
                            column.align === "right" && "text-right tabular-nums",
                          )}
                        >
                          {cell === null || cell === undefined ? "—" : String(cell)}
                        </td>
                      );
                    })}
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      );
    },

    Alert: ({ props }) => {
      const tone = props.tone ?? "info";

      const Icon =
        tone === "success"
          ? CheckCircle2
          : tone === "warning"
            ? TriangleAlert
            : tone === "danger"
              ? AlertCircle
              : Info;

      return (
        <div
          role={tone === "danger" || tone === "warning" ? "alert" : "status"}
          className={cn(
            "flex items-start gap-2.5 rounded-md border px-3.5 py-3 text-sm",
            alertToneClasses[tone],
          )}
        >
          <Icon aria-hidden className={cn("mt-0.5 size-4 shrink-0", alertIconClasses[tone])} />
          <div className="flex min-w-0 flex-col gap-0.5">
            {props.title ? <p className="font-medium">{props.title}</p> : null}
            <p className="text-xs leading-relaxed text-muted-foreground">{props.description}</p>
          </div>
        </div>
      );
    },

    Button: ({ props, emit }) => {
      const runtime = useContext(GenUIRuntimeContext);
      const variant = props.variant === "primary" ? "default" : (props.variant ?? "default");
      const disabled = Boolean(props.disabled || runtime.streaming || runtime.submitting);

      return (
        <Button
          type="button"
          variant={variant}
          size="sm"
          disabled={disabled}
          onClick={() => emit("press")}
          className="w-fit max-sm:min-h-10"
        >
          {props.label}
        </Button>
      );
    },

    Input: ({ props, bindings, emit }) => {
      const runtime = useContext(GenUIRuntimeContext);
      const [bound, setBound] = useBoundProp<string>(props.value ?? undefined, bindings?.value);
      const [local, setLocal] = useState(props.value ?? "");
      const value = bindings?.value ? (bound ?? "") : local;
      const disabled = runtime.streaming || runtime.submitting;

      return (
        <Field label={props.label} hint={props.hint ?? undefined}>
          {({ id, describedBy }) => (
            <FormInput
              id={id}
              type={props.type ?? "text"}
              value={value}
              placeholder={props.placeholder ?? undefined}
              aria-describedby={describedBy}
              disabled={disabled}
              onChange={(event) => {
                const next = event.target.value;

                if (bindings?.value) {
                  setBound(next);
                } else {
                  setLocal(next);
                }

                emit("change");
              }}
            />
          )}
        </Field>
      );
    },

    Textarea: ({ props, bindings, emit }) => {
      const runtime = useContext(GenUIRuntimeContext);
      const [bound, setBound] = useBoundProp<string>(props.value ?? undefined, bindings?.value);
      const [local, setLocal] = useState(props.value ?? "");
      const value = bindings?.value ? (bound ?? "") : local;
      const disabled = runtime.streaming || runtime.submitting;

      return (
        <Field label={props.label} hint={props.hint ?? undefined}>
          {({ id, describedBy }) => (
            <FormTextarea
              id={id}
              rows={props.rows ?? 3}
              value={value}
              placeholder={props.placeholder ?? undefined}
              aria-describedby={describedBy}
              disabled={disabled}
              onChange={(event) => {
                const next = event.target.value;

                if (bindings?.value) {
                  setBound(next);
                } else {
                  setLocal(next);
                }

                emit("change");
              }}
            />
          )}
        </Field>
      );
    },

    Select: ({ props, bindings, emit }) => {
      const runtime = useContext(GenUIRuntimeContext);
      const [bound, setBound] = useBoundProp<string>(props.value ?? undefined, bindings?.value);
      const [local, setLocal] = useState(props.value ?? "");
      const value = bindings?.value ? (bound ?? "") : local;
      const disabled = runtime.streaming || runtime.submitting;

      return (
        <Field label={props.label} hint={props.hint ?? undefined}>
          {({ id, describedBy }) => (
            <FormSelect
              id={id}
              value={value}
              aria-describedby={describedBy}
              disabled={disabled}
              onChange={(event) => {
                const next = event.target.value;

                if (bindings?.value) {
                  setBound(next);
                } else {
                  setLocal(next);
                }

                emit("change");
              }}
            >
              {props.placeholder ? (
                <option value="" disabled>
                  {props.placeholder}
                </option>
              ) : null}
              {(props.options ?? []).map((option) => (
                <option key={option.value} value={option.value}>
                  {option.label}
                </option>
              ))}
            </FormSelect>
          )}
        </Field>
      );
    },

    Switch: ({ props, bindings, emit }) => {
      const runtime = useContext(GenUIRuntimeContext);
      const id = useId();
      const [bound, setBound] = useBoundProp<boolean>(props.checked ?? undefined, bindings?.checked);
      const [local, setLocal] = useState(Boolean(props.checked));
      const checked = bindings?.checked ? Boolean(bound) : local;
      const disabled = runtime.streaming || runtime.submitting;

      return (
        <div className="flex items-center justify-between gap-3 rounded-md border border-border bg-background/60 px-3 py-2.5">
          <div className="flex min-w-0 flex-col gap-0.5">
            <label htmlFor={id} className="text-sm font-medium text-foreground">
              {props.label}
            </label>
            {props.description ? (
              <span className="text-xs text-muted-foreground">{props.description}</span>
            ) : null}
          </div>
          <Switch
            id={id}
            checked={checked}
            disabled={disabled}
            onCheckedChange={(next) => {
              if (bindings?.checked) {
                setBound(next);
              } else {
                setLocal(next);
              }

              emit("change");
            }}
          />
        </div>
      );
    },
  },
  actions: {
    reply: noopAction,
    copy: noopAction,
    open_url: noopAction,
  },
});

export function GenUIUnknownElement({ element }: ComponentRenderProps) {
  return (
    <div className="rounded-md border border-dashed border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
      Unsupported UI component: <code className="font-mono">{element.type}</code>
    </div>
  );
}
