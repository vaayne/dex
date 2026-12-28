import { useEffect, useId, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import type {
  ModelConfig,
  ModelTemplate,
  ProviderModel,
  ProviderModelsInput,
} from "../api/generated/types.gen";
import { searchModelTemplatesOptions } from "../api/generated/@tanstack/react-query.gen";
import { listProviderModels } from "../api/generated/sdk.gen";
import { errorText } from "../lib/queries";
import { RefreshCw, RotateCcw, SlidersHorizontal } from "lucide-react";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Switch } from "./ui/switch";
import { IconButton } from "./icon-button";
import { Input } from "./form";

export const cliSetupHint =
  "Make sure Node.js 24 or newer is installed on the selected Runner, then check the command and runtime login.";

export function cliPresetProviderId(runtimeId: string, runnerName: string, reserved: string[]): string {
  if (!reserved.includes(runtimeId)) return runtimeId;

  const runnerSlug = runnerName
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-|-$/g, "");

  const stem = `${runtimeId}-${runnerSlug || "runner"}`.slice(0, 40).replace(/-+$/g, "");

  return uniqueProviderId(stem, reserved);
}

export function uniqueProviderId(stem: string, reserved: string[]) {
  let candidate = stem;

  for (let suffix = 2; reserved.includes(candidate); suffix++) {
    const tail = `-${suffix}`;
    candidate = stem.slice(0, 40 - tail.length) + tail;
  }

  return candidate;
}

export const DEFAULT_CUSTOM_MODEL_CONFIG: ModelConfig = {
  contextWindow: 272000,
  maxOutputTokens: 65536,
  reasoning: true,
  input: ["text"],
};

const EMPTY_CONFIGS: Record<string, ModelConfig> = {};

export function formatTokenCount(tokens: number): string {
  if (tokens >= 1_000_000) {
    const m = tokens / 1_000_000;

    return `${Number.isInteger(m) ? m : Math.round(m * 10) / 10}M`;
  }

  return tokens >= 1_000 ? `${Math.round(tokens / 1_000)}k` : String(tokens);
}

export function effectiveModelConfig(row: ProviderModel, override?: ModelConfig): ModelConfig {
  if (override) return override;

  return {
    contextWindow: row.contextWindow ?? DEFAULT_CUSTOM_MODEL_CONFIG.contextWindow,
    maxOutputTokens: row.maxOutputTokens ?? DEFAULT_CUSTOM_MODEL_CONFIG.maxOutputTokens,
    reasoning: row.reasoning ?? DEFAULT_CUSTOM_MODEL_CONFIG.reasoning,
    input: row.input?.length ? row.input : DEFAULT_CUSTOM_MODEL_CONFIG.input,
  };
}

export function capabilitySummary(cfg: ModelConfig): string {
  return [
    formatTokenCount(cfg.contextWindow),
    ...(cfg.reasoning ? ["Think"] : []),
    ...(cfg.input.includes("image") ? ["Vision"] : []),
  ].join(" · ");
}

/**
 * Lists models from an HTTP endpoint while the user types. A local CLI runs only on request.
 * The caller keeps `input` stable between renders and passes null for invalid fields.
 */
export function ProviderModels({
  input,
  isCli,
  autoList,
  all,
  onAllChange,
  selected,
  onSelectedChange,
  configs = EMPTY_CONFIGS,
  onConfigsChange,
  error,
}: {
  input: ProviderModelsInput | null;
  isCli: boolean;
  autoList: boolean;
  all: boolean;
  onAllChange: (all: boolean) => void;
  selected: string[];
  onSelectedChange: (selected: string[]) => void;
  configs?: Record<string, ModelConfig>;
  onConfigsChange?: (configs: Record<string, ModelConfig>) => void;
  error?: string;
}) {
  const [settled, setSettled] = useState(!isCli || autoList ? input : null);
  useEffect(() => {
    if (isCli) return;

    const timer = setTimeout(() => setSettled(input), 500);

    return () => clearTimeout(timer);
  }, [isCli, input]);

  const requested = !!input && ((isCli && autoList) || settled === input);

  const listing = useQuery({
    queryKey: ["provider-models", input],
    queryFn: async ({ signal }) => {
      // SAFETY: a listing starts only when input is valid.
      const { data } = await listProviderModels({ body: input!, signal, throwOnError: true });

      return data.models;
    },
    enabled: requested,
    refetchOnWindowFocus: !isCli,
    refetchOnReconnect: !isCli,
    retry: false,
    staleTime: 0,
    // The key holds the API key, so the cache must not keep it.
    gcTime: 0,
  });

  const titleId = useId();
  const [text, setText] = useState("");
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const editorRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (expandedId) editorRef.current?.scrollIntoView({ block: "nearest" });
  }, [expandedId]);

  const listed = requested ? (listing.data ?? []) : [];
  const failed = requested && listing.isError;

  // Enabled or configured IDs that the endpoint does not list stay visible, so a save never drops them silently.
  const extraIds = [...selected, ...Object.keys(configs)].filter(
    (id, index, arr) => arr.indexOf(id) === index && !listed.some((m) => m.id === id),
  );

  const rows: ProviderModel[] = [...listed, ...extraIds.map((id) => ({ id, name: id }))];

  const pending = !!input && (requested ? listing.isFetching : !isCli);
  // Keep manual entry available if the CLI does not report a model ID.
  const showField = !input || isCli || rows.length > 0 || (!!input && !pending);
  const needle = text.trim();

  const shown = needle
    ? rows.filter(
        (m) =>
          m.id.toLowerCase().includes(needle.toLowerCase()) ||
          m.name.toLowerCase().includes(needle.toLowerCase()),
      )
    : rows;

  const canAdd = !!needle && !rows.some((m) => m.id === needle);
  const unmatchedCount = !isCli ? listed.filter((m) => !m.matched && !configs[m.id]).length : 0;
  const editingRow = !isCli && expandedId ? (rows.find((m) => m.id === expandedId) ?? null) : null;

  function toggle(id: string) {
    if (all) {
      onAllChange(false);
      onSelectedChange(rows.flatMap((m) => (m.id === id ? [] : [m.id])));
    } else
      onSelectedChange(selected.includes(id) ? selected.filter((value) => value !== id) : [...selected, id]);
  }

  function toggleAll() {
    onAllChange(!all);

    // Clearing "All" starts an empty choice, so the user picks only what they need.
    if (all) onSelectedChange([]);
  }

  function add() {
    if (!canAdd) return;

    onAllChange(false);
    onSelectedChange([...(all ? rows.map((m) => m.id) : selected), needle]);
    setText("");
  }

  function resetConfig(id: string) {
    if (!onConfigsChange) return;

    const next = { ...configs };
    delete next[id];
    onConfigsChange(next);
  }

  return (
    <div role="group" aria-labelledby={titleId} className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-center justify-between gap-3">
        <span id={titleId} className="text-xs font-medium text-foreground">
          Models
        </span>
        <span className="flex items-center gap-1 text-xs text-muted-foreground">
          <span aria-live="polite">
            {!input
              ? isCli
                ? "Enter a runtime first"
                : "Enter the base URL first"
              : pending
                ? "Listing…"
                : requested && !failed
                  ? `${listed.length} listed${unmatchedCount ? ` · ${unmatchedCount} default` : ""}`
                  : ""}
          </span>
          {isCli ? (
            <Button
              type="button"
              variant="secondary"
              size="xs"
              disabled={!input || pending}
              onClick={() => {
                if (requested) void listing.refetch();
                else setSettled(input);
              }}
            >
              Load models
            </Button>
          ) : (
            <IconButton
              label="List models again"
              className="size-7"
              disabled={!input || pending}
              onClick={() => void listing.refetch()}
            >
              <RefreshCw size={14} aria-hidden className={pending ? "animate-spin" : undefined} />
            </IconButton>
          )}
        </span>
      </div>

      {failed && !pending ? (
        <p className="text-xs text-red">
          {errorText(listing.error)}. {isCli ? cliSetupHint : "Check the URL and the key, or add a model ID."}
        </p>
      ) : null}

      {rows.length ? (
        <ul
          className={
            editingRow
              ? "max-h-44 overflow-y-auto rounded-md bg-card py-1 shadow-card"
              : "max-h-60 overflow-y-auto rounded-md bg-card py-1 shadow-card"
          }
        >
          <li className="border-b border-border">
            <label className="flex cursor-pointer items-center gap-2.5 px-3 py-1.5 text-sm hover:bg-muted">
              <input
                type="checkbox"
                className="accent-primary"
                checked={all}
                ref={(el) => {
                  if (el) el.indeterminate = !all && selected.length > 0;
                }}
                onChange={toggleAll}
              />
              <span className="font-medium text-foreground">All models</span>
              <span className="ml-auto text-xs text-muted-foreground">Includes new ones</span>
            </label>
          </li>
          {shown.map((m) => {
            const custom = configs[m.id];
            const expanded = !isCli && expandedId === m.id;

            return (
              <li key={m.id}>
                <div
                  className={
                    expanded
                      ? "flex items-center gap-2 bg-muted px-3 py-1.5 text-sm"
                      : "flex items-center gap-2 px-3 py-1.5 text-sm hover:bg-muted"
                  }
                >
                  <label
                    className="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5"
                    title={m.name !== m.id ? `${m.name} (${m.id})` : m.id}
                  >
                    <input
                      type="checkbox"
                      className="accent-primary"
                      checked={all || selected.includes(m.id)}
                      onChange={() => toggle(m.id)}
                    />
                    <span className="min-w-0 truncate font-mono text-xs">{m.id}</span>
                    {isCli && m.name !== m.id ? (
                      <span className="min-w-0 truncate text-xs text-muted-foreground">{m.name}</span>
                    ) : null}
                  </label>
                  {!isCli && onConfigsChange ? (
                    <div className="flex shrink-0 items-center gap-1.5">
                      {custom ? (
                        <Badge
                          variant="secondary"
                          className="h-5 bg-sidebar-accent px-1.5 text-xs text-sidebar-accent-foreground"
                        >
                          Custom
                        </Badge>
                      ) : m.matched ? (
                        <span className="hidden text-xs text-muted-foreground sm:inline">
                          {capabilitySummary(effectiveModelConfig(m))}
                        </span>
                      ) : (
                        <Badge variant="secondary" className="h-5 px-1.5 text-xs">
                          Default
                        </Badge>
                      )}
                      <IconButton
                        label={`Configure ${m.id}`}
                        className="size-6"
                        aria-expanded={expanded}
                        onClick={() => setExpandedId(expanded ? null : m.id)}
                      >
                        <SlidersHorizontal size={13} aria-hidden />
                      </IconButton>
                    </div>
                  ) : null}
                </div>
              </li>
            );
          })}
          {!shown.length ? (
            <li className="px-3 py-1.5 text-xs text-muted-foreground">No model matches.</li>
          ) : null}
        </ul>
      ) : null}

      {editingRow && onConfigsChange ? (
        <div ref={editorRef}>
          <ModelConfigEditor
            key={editingRow.id}
            model={editingRow}
            value={effectiveModelConfig(editingRow, configs[editingRow.id])}
            isCustom={!!configs[editingRow.id]}
            onChange={(next) => onConfigsChange({ ...configs, [editingRow.id]: next })}
            onReset={() => resetConfig(editingRow.id)}
            onClose={() => setExpandedId(null)}
          />
        </div>
      ) : null}

      {showField ? (
        <div className="flex gap-2">
          <Input
            aria-label="Filter or add a model ID"
            className="font-mono"
            placeholder={rows.length ? "Filter or add a model ID" : "Add a model ID"}
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              // Enter adds the ID; it must not submit the provider form.
              if (e.key === "Enter") {
                e.preventDefault();
                add();
              }
            }}
          />
          {canAdd ? (
            <Button type="button" variant="secondary" onClick={add}>
              Add
            </Button>
          ) : null}
        </div>
      ) : null}

      {error ? <p className="text-xs text-red">{error}</p> : null}
    </div>
  );
}

function ModelConfigEditor({
  model,
  value,
  isCustom,
  onChange,
  onReset,
  onClose,
}: {
  model: ProviderModel;
  value: ModelConfig;
  isCustom: boolean;
  onChange: (next: ModelConfig) => void;
  onReset: () => void;
  onClose: () => void;
}) {
  const [query, setQuery] = useState("");
  const [debounced, setDebounced] = useState("");
  const [open, setOpen] = useState(false);

  useEffect(() => {
    const timer = setTimeout(() => setDebounced(query.trim()), 150);

    return () => clearTimeout(timer);
  }, [query]);

  const templates = useQuery({
    ...searchModelTemplatesOptions({ query: { q: debounced, limit: 8 } }),
    enabled: open,
    staleTime: 60_000,
  });

  const invalid =
    value.contextWindow < 1 || value.maxOutputTokens < 1 || value.maxOutputTokens > value.contextWindow;

  function apply(tpl: ModelTemplate) {
    onChange({
      contextWindow: tpl.contextWindow,
      maxOutputTokens: tpl.maxOutputTokens,
      reasoning: tpl.reasoning,
      input: tpl.input.length ? tpl.input : ["text"],
    });
    setQuery("");
    setOpen(false);
  }

  return (
    <div className="flex flex-col gap-2.5 rounded-md border border-border bg-muted/40 p-3">
      <div className="flex items-center justify-between gap-2">
        <span className="min-w-0 truncate font-mono text-xs font-medium text-foreground">{model.id}</span>
        <span className={invalid ? "shrink-0 text-xs text-red" : "shrink-0 text-xs text-muted-foreground"}>
          {invalid ? "Max output > context" : isCustom ? "Custom" : model.matched ? "Auto" : "Default"}
        </span>
      </div>

      <div className="flex flex-col gap-1">
        <Input
          aria-label={`Search template for ${model.id}`}
          placeholder="Fill from known model template…"
          value={query}
          onFocus={() => setOpen(true)}
          onChange={(e) => {
            setQuery(e.target.value);
            setOpen(true);
          }}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.stopPropagation();
              setOpen(false);
            }
          }}
        />
        {open ? (
          <div className="max-h-36 overflow-y-auto rounded-md border border-border bg-card">
            {templates.isPending ? (
              <p className="px-2.5 py-2 text-xs text-muted-foreground">Searching…</p>
            ) : templates.isError ? (
              <p className="px-2.5 py-2 text-xs text-red">Could not load templates.</p>
            ) : templates.data.models.length ? (
              <ul role="listbox" aria-label="Model templates" className="divide-y divide-border">
                {templates.data.models.map((tpl) => (
                  <li key={`${tpl.source}:${tpl.id}`}>
                    <button
                      type="button"
                      className="flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-xs hover:bg-muted"
                      onClick={() => apply(tpl)}
                    >
                      <span className="min-w-0 flex-1 truncate font-mono text-foreground">{tpl.id}</span>
                      <span className="shrink-0 text-muted-foreground">{capabilitySummary(tpl)}</span>
                    </button>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="px-2.5 py-2 text-xs text-muted-foreground">No matching templates.</p>
            )}
          </div>
        ) : null}
      </div>

      <div className="grid grid-cols-2 gap-2">
        <label className="flex flex-col gap-1 text-xs text-muted-foreground">
          <span>Context window</span>
          <Input
            type="number"
            min={1}
            max={2147483647}
            className="font-mono"
            value={value.contextWindow || ""}
            onChange={(e) => onChange({ ...value, contextWindow: Number.parseInt(e.target.value, 10) || 0 })}
          />
        </label>
        <label className="flex flex-col gap-1 text-xs text-muted-foreground">
          <span>Max output</span>
          <Input
            type="number"
            min={1}
            max={2147483647}
            className="font-mono"
            value={value.maxOutputTokens || ""}
            onChange={(e) =>
              onChange({ ...value, maxOutputTokens: Number.parseInt(e.target.value, 10) || 0 })
            }
          />
        </label>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-4">
          <label className="flex cursor-pointer items-center gap-2 text-xs text-foreground">
            <Switch
              checked={value.reasoning}
              onCheckedChange={(checked) => onChange({ ...value, reasoning: checked })}
            />
            <span>Reasoning</span>
          </label>
          <label className="flex cursor-pointer items-center gap-2 text-xs text-foreground">
            <Switch
              checked={value.input.includes("image")}
              onCheckedChange={(checked) =>
                onChange({ ...value, input: checked ? ["text", "image"] : ["text"] })
              }
            />
            <span>Image input</span>
          </label>
        </div>
        <div className="flex items-center gap-1.5">
          {isCustom ? (
            <Button type="button" variant="ghost" size="xs" onClick={onReset}>
              <RotateCcw size={12} aria-hidden />
              Reset
            </Button>
          ) : null}
          <Button type="button" variant="secondary" size="xs" onClick={onClose}>
            Done
          </Button>
        </div>
      </div>
    </div>
  );
}
