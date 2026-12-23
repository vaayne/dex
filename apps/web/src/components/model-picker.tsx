import { useRef, useState, type CSSProperties, type ReactElement } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Check, ChevronDown, Eye, Search, Sparkles, X } from "lucide-react";
import {
  getBotOptions,
  getSettingsOptions,
  listModelsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Model, Settings, ThinkingLevel } from "../api/generated/types.gen";
import { useApp } from "../lib/app-state";
import { saveModel, thinkingNames } from "../lib/bot";
import { useBotId } from "../lib/bot-scope";
import { instructionsDirty } from "../lib/instructions";
import { useNativeBackOverlay } from "../lib/native-host";
import { cn } from "../lib/utils";
import { BottomSheet } from "./dialog";
import { Failure, Spinner } from "./feedback";
import { ProviderLogo, providerKind } from "./provider-logo";
import { ScrollFadeOverlay, useScrollFade } from "./scroll-fade";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Command, CommandGroup, CommandInput, CommandList, CommandItem } from "./ui/command";
import { Input } from "./ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

type Group = { id: string; name: string; args?: string; error?: string; models: Model[] };

const byName = (a: { name: string; id: string }, b: { name: string; id: string }) =>
  a.name.localeCompare(b.name, undefined, { sensitivity: "base" }) || a.id.localeCompare(b.id);

// Every saved provider gets a group, also one without models. Models of a provider that is not
// saved (the faux provider in tests) get a group too. Groups and models sort by name, then ID.
export function modelGroups(settings: Settings, models: Model[]): Group[] {
  const byProvider = new Map<string, Group>();

  for (const { id, name, args, error } of settings.providers)
    byProvider.set(id, { id, name, args, error, models: [] });

  for (const model of models) {
    const id = model.provider;
    let group = byProvider.get(id);

    if (!group) {
      group = { id, name: id, models: [] };
      byProvider.set(id, group);
    }

    group.models.push(model);
  }

  for (const group of byProvider.values()) group.models.sort(byName);

  return [...byProvider.values()].sort(byName);
}

// A provider that matches by name or ID keeps all its models. Otherwise only the models that
// match by name or ID stay, and a group without them goes.
export function searchModelGroups(list: Group[], query: string): Group[] {
  const q = query.trim().toLowerCase();

  if (!q) return list;

  const has = (x: { name: string; id: string }) =>
    x.name.toLowerCase().includes(q) || x.id.toLowerCase().includes(q);

  return list.flatMap((g) => {
    const models = has(g) ? g.models : g.models.filter(has);

    return models.length ? [{ ...g, models }] : [];
  });
}

/** The model of one session or override field. null clears or follows the default. */
export type ModelOverride = {
  value: { provider: string; modelId: string } | null;
  defaultName: string;
  clearLabel?: string;
  allowDefault?: boolean;
  thinkingLevel?: ThinkingLevel;
  save: (model: Model | null, thinkingLevel: ThinkingLevel) => Promise<void>;
};

export function formatContextWindow(n?: number) {
  if (!n || n <= 0) return undefined;

  if (n >= 1_000_000) return `${Number((n / 1_000_000).toFixed(1))}M`;

  if (n >= 1_000) return `${Math.round(n / 1_000)}K`;

  return String(n);
}

export function resolveThinkingLevel(model: Model, currentLevel: ThinkingLevel): ThinkingLevel {
  return model.reasoning && model.thinkingLevels.includes(currentLevel) ? currentLevel : "";
}

/**
 * Keeps the Model Picker open after picking a model whose thinking level can be adjusted,
 * so the Owner can immediately slide or step the thinking effort before dismissing.
 */
export function shouldCloseOnModelPick(model: Model, supportsThinking: boolean): boolean {
  return !(supportsThinking && model.reasoning && model.thinkingLevels.length > 0);
}

/**
 * Maps a pointer X coordinate along a horizontal thinking slider track to a clamped continuous
 * stop position (`0..count-1`) and snapped stop index.
 */
export function thinkingSliderPosition(
  clientX: number,
  rect: { left: number; width: number },
  count: number,
) {
  if (count <= 1 || rect.width <= 0) return { rawPos: 0, index: 0 };

  const normalized = ((clientX - rect.left) / rect.width) * count - 0.5;
  const rawPos = Math.min(count - 1, Math.max(0, normalized));

  return { rawPos, index: Math.round(rawPos) };
}

export function thinkingStopLabel(level: ThinkingLevel, count: number): string {
  if (count >= 6) {
    if (level === "xhigh") return "XHigh";

    if (level === "minimal") return "Min";
  }

  return thinkingNames[level];
}

export function defaultExpandedProviders(providers: Group[], activeProviderId?: string) {
  if (providers.length <= 3) return providers.map(({ id }) => id);

  return [providers.find(({ id }) => id === activeProviderId)?.id ?? providers[0].id];
}

const modelKey = ({ provider, id }: Pick<Model, "provider" | "id">) => `${provider}/${id}`;

const modelRow =
  "flex w-full min-w-0 items-center gap-2 rounded-md px-2 text-left data-[checked=true]:bg-sidebar-accent data-[checked=true]:font-semibold data-[checked=true]:text-sidebar-accent-foreground";

const providerRow =
  "w-full min-w-0 justify-start gap-2 aria-pressed:bg-sidebar-accent aria-pressed:font-semibold aria-pressed:text-sidebar-accent-foreground";

type ModelPick = { model: Model | null; level: ThinkingLevel; close: boolean };

export function ModelPicker({
  label,
  trigger,
  override,
  side,
}: {
  trigger: ReactElement;
  label?: string;
  override?: ModelOverride;
  side?: "top" | "bottom";
}) {
  const botId = useBotId();
  const { notify } = useApp();
  const [open, setOpen] = useState(false);
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const [sheet, setSheet] = useState(false);
  const [previewModel, setPreviewModel] = useState<Model | null>(null);
  const draggingThinkingRef = useRef(false);
  const close = () => setOpen(false);

  const save = useMutation({
    mutationFn: ({ model, level }: ModelPick) =>
      override
        ? override.save(model, level)
        : model
          ? saveModel(botId, model.provider, model.id, level)
          : Promise.resolve(),
    onSuccess: (_, { model, close: shouldClose }) => {
      if (shouldClose) close();

      if (!override && model) notify(`The bot model is now ${model.name}. It applies from the next message.`);
    },
  });

  useNativeBackOverlay(open && !sheet, () => {
    if (!save.isPending) close();
  });

  const title = label ?? (override ? "Session model" : "Bot model");

  const list = open ? (
    <ModelList
      override={override}
      mobile={sheet}
      previewModel={previewModel}
      onPreview={setPreviewModel}
      onDraggingThinking={(dragging) => {
        draggingThinkingRef.current = dragging;
      }}
      pendingPick={save.isPending ? save.variables : undefined}
      error={save.isError ? save.error : undefined}
      onPick={(pick, sameSelection) => {
        if (save.isPending) return;

        if (!sameSelection) save.mutate(pick);
        else if (pick.close) close();
        else save.reset();
      }}
      onLeave={close}
    />
  ) : null;

  return (
    <Popover
      open={open && !sheet}
      onOpenChange={(next, details) => {
        if (save.isPending || (!next && draggingThinkingRef.current)) {
          details.cancel();

          return;
        }

        if (next) {
          const small = globalThis.matchMedia?.("(width < 40rem)").matches ?? false;
          setSheet(small);
          save.reset();
          setPreviewModel(null);
          draggingThinkingRef.current = false;
          setAnchor(
            small && details.trigger instanceof HTMLElement
              ? details.trigger
              : (details.trigger?.closest("form") ?? null),
          );
        }

        setOpen(next);
      }}
    >
      <PopoverTrigger render={trigger} />
      {sheet ? (
        <BottomSheet
          open={open}
          onOpenChange={setOpen}
          title={title}
          visibleTitle
          pending={save.isPending}
          finalFocus={() => anchor}
          className="h-[85dvh] max-h-[88dvh] [&>[data-drawer-content]]:flex-1"
        >
          {list}
        </BottomSheet>
      ) : (
        <PopoverContent
          anchor={anchor ?? undefined}
          align={anchor ? "end" : "start"}
          side={side}
          sideOffset={6}
          aria-label={title}
          onMouseLeave={() => {
            if (!draggingThinkingRef.current) setPreviewModel(null);
          }}
          className="z-[60] flex max-h-[min(460px,65dvh,var(--available-height))] w-[540px] max-w-[calc(100dvw-1rem)] flex-col gap-0 overflow-hidden rounded-2xl bg-popover p-0 outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {list}
        </PopoverContent>
      )}
    </Popover>
  );
}

type ThinkingDragState = {
  pointerId: number;
  model: Model;
  levels: ThinkingLevel[];
  index: number;
  rawPos: number;
};

function ThinkingLevelSlider({
  model,
  levels,
  resolvedIndex,
  isCurrentModel,
  busy,
  mobile,
  onDragChange,
  onCommit,
}: {
  model: Model;
  levels: ThinkingLevel[];
  resolvedIndex: number;
  isCurrentModel: boolean;
  busy: boolean;
  mobile: boolean;
  onDragChange: (dragging: boolean) => void;
  onCommit: (model: Model, level: ThinkingLevel) => void;
}) {
  const trackRef = useRef<HTMLDivElement>(null);
  const dragRef = useRef<ThinkingDragState | null>(null);
  const [dragVisual, setDragVisual] = useState<ThinkingDragState | null>(null);

  const activeModel = dragVisual?.model ?? model;
  const activeLevels = dragVisual?.levels ?? levels;
  const activeIndex = dragVisual ? dragVisual.index : Math.max(0, Math.min(levels.length - 1, resolvedIndex));
  const thumbPos = dragVisual ? dragVisual.rawPos : activeIndex;
  const dragging = dragVisual !== null;
  const activeLevel = activeLevels[activeIndex] ?? "";
  const activeLabel = thinkingNames[activeLevel];
  const highlighted = dragging || isCurrentModel;

  function clearDrag() {
    dragRef.current = null;
    setDragVisual(null);
    onDragChange(false);
  }

  function locate(clientX: number, count: number) {
    const rect = trackRef.current?.getBoundingClientRect();

    return thinkingSliderPosition(clientX, rect ?? { left: 0, width: 0 }, count);
  }

  // SAFETY: CSSProperties omits custom property keys, while React passes --* keys directly to inline styles.
  const sliderStyle = {
    "--dex-slider-count": activeLevels.length,
    "--dex-slider-pos": thumbPos,
  } as CSSProperties;

  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex min-w-0 items-center justify-between gap-2 text-xs">
        <p className="min-w-0 truncate text-muted-foreground">
          <strong className="font-medium text-foreground">Thinking</strong> · {activeModel.name}
        </p>
        <span
          data-testid="thinking-level-value"
          className={cn(
            "shrink-0 font-mono text-xs font-medium tabular-nums",
            highlighted ? "text-sidebar-accent-foreground" : "text-muted-foreground",
          )}
        >
          {activeLabel}
        </span>
      </div>
      <div
        ref={trackRef}
        role="slider"
        tabIndex={busy ? -1 : 0}
        aria-label={`Thinking level for ${activeModel.name}`}
        aria-orientation="horizontal"
        aria-valuemin={0}
        aria-valuemax={activeLevels.length - 1}
        aria-valuenow={activeIndex}
        aria-valuetext={activeLabel}
        aria-disabled={busy || undefined}
        data-dragging={dragging || undefined}
        data-testid="thinking-level-slider"
        className={cn(
          "dex-thinking-track relative rounded-xl border border-border bg-background p-1 outline-none focus-visible:ring-2 focus-visible:ring-ring",
          busy && "pointer-events-none opacity-50",
        )}
        onPointerDown={(event) => {
          if (busy) return;

          if (event.pointerType === "mouse" && event.button !== 0) return;

          event.preventDefault();
          event.currentTarget.focus({ preventScroll: true });

          try {
            event.currentTarget.setPointerCapture(event.pointerId);
          } catch {
            // Synthetic events in tests may not have an active pointer ID to capture.
          }

          const { rawPos, index } = locate(event.clientX, levels.length);

          const next: ThinkingDragState = {
            pointerId: event.pointerId,
            model,
            levels,
            index,
            rawPos,
          };

          dragRef.current = next;
          setDragVisual(next);
          onDragChange(true);
        }}
        onPointerMove={(event) => {
          const current = dragRef.current;

          if (!current || current.pointerId !== event.pointerId) return;

          const { rawPos, index } = locate(event.clientX, current.levels.length);

          current.rawPos = rawPos;
          current.index = index;
          setDragVisual({ ...current });
        }}
        onPointerUp={(event) => {
          const current = dragRef.current;

          if (!current || current.pointerId !== event.pointerId) return;

          const { index } = locate(event.clientX, current.levels.length);
          const chosenModel = current.model;
          const chosenLevel = current.levels[index] ?? "";

          try {
            if (event.currentTarget.hasPointerCapture(event.pointerId)) {
              event.currentTarget.releasePointerCapture(event.pointerId);
            }
          } catch {
            // Ignore synthetic capture release errors.
          }

          clearDrag();
          onCommit(chosenModel, chosenLevel);
        }}
        onPointerCancel={(event) => {
          const current = dragRef.current;

          if (!current || current.pointerId !== event.pointerId) return;

          clearDrag();
        }}
        onKeyDown={(event) => {
          if (busy) return;

          if (event.key === "Escape" && dragRef.current) {
            event.preventDefault();
            event.stopPropagation();
            clearDrag();

            return;
          }

          const max = activeLevels.length - 1;
          let nextIndex: number | undefined;

          switch (event.key) {
            case "ArrowRight":
            case "ArrowUp":
              nextIndex = Math.min(max, activeIndex + 1);
              break;
            case "ArrowLeft":
            case "ArrowDown":
              nextIndex = Math.max(0, activeIndex - 1);
              break;
            case "Home":
              nextIndex = 0;
              break;
            case "End":
              nextIndex = max;
              break;
            case "Enter":
            case " ":
              nextIndex = activeIndex;
              break;
            default:
              return;
          }

          event.preventDefault();
          event.stopPropagation();
          onCommit(activeModel, activeLevels[nextIndex] ?? "");
        }}
      >
        <div
          style={sliderStyle}
          className={cn("relative grid auto-cols-fr grid-flow-col items-center", mobile ? "min-h-11" : "h-8")}
        >
          <span
            aria-hidden
            data-dragging={dragging || undefined}
            data-testid="thinking-level-thumb"
            className={cn(
              "dex-thinking-thumb pointer-events-none absolute inset-y-0 left-0 rounded-lg border",
              highlighted
                ? "border-primary/30 bg-sidebar-accent shadow-sm"
                : "border-border bg-card shadow-sm",
            )}
          />
          {activeLevels.map((level, index) => {
            const selected = index === activeIndex;
            const fullName = thinkingNames[level];

            return (
              <span
                key={level || "default"}
                aria-hidden
                data-value={level || "default"}
                data-active={selected || undefined}
                title={fullName}
                className={cn(
                  "relative z-10 flex min-w-0 items-center justify-center truncate px-1 text-center text-xs transition-colors duration-150",
                  selected
                    ? highlighted
                      ? "font-semibold text-sidebar-accent-foreground"
                      : "font-medium text-foreground"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                {thinkingStopLabel(level, activeLevels.length)}
              </span>
            );
          })}
        </div>
      </div>
    </div>
  );
}

function ModelList({
  override,
  mobile,
  previewModel,
  onPreview,
  onDraggingThinking,
  pendingPick,
  error,
  onPick,
  onLeave,
}: {
  override?: ModelOverride;
  mobile: boolean;
  previewModel: Model | null;
  onPreview: (model: Model | null) => void;
  onDraggingThinking: (dragging: boolean) => void;
  pendingPick?: ModelPick;
  error?: unknown;
  onPick: (pick: ModelPick, sameSelection: boolean) => void;
  onLeave: () => void;
}) {
  const botId = useBotId();
  const settings = useQuery(getSettingsOptions());
  const botQuery = useQuery({ ...getBotOptions({ path: { botId } }), enabled: !override });
  const models = useQuery({ ...listModelsOptions(), refetchOnMount: "always" });
  const { draft } = useApp();
  const [query, setQuery] = useState("");
  const [provider, setProvider] = useState("");
  const [expanded, setExpanded] = useState<string[]>();
  const [searchExpanded, setSearchExpanded] = useState<string[]>();
  const [highlighted, setHighlighted] = useState("");
  const keyboardPreview = useRef(false);
  const searchRef = useRef<HTMLInputElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  const loaded = !!settings.data && !!models.data && (!!override || !!botQuery.data);
  const fade = useScrollFade(scroller, "bottom", mobile && loaded);
  const bot = override ? undefined : botQuery.data;
  const chosen = override ? override.value : bot?.modelId ? bot : null;
  const current = chosen ? `${chosen.provider}/${chosen.modelId}` : "";
  const currentLevel = override?.thinkingLevel ?? bot?.thinkingLevel ?? "";
  const all = models.data?.models ?? [];
  const pending = pendingPick ? pendingPick.model : undefined;
  const effectiveCurrent = pendingPick ? (pendingPick.model ? modelKey(pendingPick.model) : "") : current;
  const effectiveLevel = pendingPick ? pendingPick.level : currentLevel;
  const currentModel = all.find((model) => modelKey(model) === effectiveCurrent);
  const supportsThinking = !override || override.thinkingLevel !== undefined;
  const dirty = !override && instructionsDirty(draft, bot);
  const busy = pendingPick !== undefined;

  if (settings.isPending || models.isPending || (!override && botQuery.isPending))
    return (
      <div role="status" className="flex items-center gap-2 p-3 text-xs text-muted-foreground">
        <Spinner /> Loading models…
      </div>
    );

  if (settings.isError || models.isError || (!override && botQuery.isError))
    return (
      <div className="p-2">
        <Failure
          title="Could not load the models"
          error={settings.error ?? models.error ?? (!override ? botQuery.error : null)}
          retry={() => {
            void settings.refetch();
            void models.refetch();

            if (!override) void botQuery.refetch();
          }}
        />
      </div>
    );

  if (!settings.data.providers.length && !all.length)
    return (
      <p className="p-3 text-xs text-muted-foreground">
        No providers yet.{" "}
        <Link
          className="font-medium text-sidebar-accent-foreground underline"
          to="/settings/providers"
          onClick={onLeave}
        >
          Add a provider
        </Link>{" "}
        to see its models.
      </p>
    );

  const providers = modelGroups(settings.data, all);
  const searching = Boolean(query.trim());

  const shown = searchModelGroups(
    providers.filter((group) => mobile || !provider || group.id === provider),
    query,
  );

  const visibleModels = shown.flatMap((group) => group.models);

  const activePreview =
    previewModel && visibleModels.some((model) => modelKey(model) === modelKey(previewModel))
      ? previewModel
      : null;

  const targetModel = activePreview ?? currentModel;

  const shownIds = shown.map(({ id }) => id);

  const openIds = searching
    ? (searchExpanded ?? shownIds)
    : (expanded ?? defaultExpandedProviders(providers, chosen?.provider));

  const allOpen = shownIds.every((id) => openIds.includes(id));
  const setOpenIds = searching ? setSearchExpanded : setExpanded;
  const defaultLabel = override?.clearLabel ?? `Use default (${override?.defaultName})`;
  const allowDefault = override && override.allowDefault !== false && !searching;

  function pick(model: Model | null, level: ThinkingLevel, close: boolean) {
    const sameModel = (model ? modelKey(model) : "") === current;

    onPick({ model, level, close }, sameModel && level === currentLevel);
  }

  function pickRow(model: Model) {
    const closeAfter = shouldCloseOnModelPick(model, supportsThinking);

    if (!closeAfter) onPreview(model);

    pick(model, closeAfter ? "" : resolveThinkingLevel(model, currentLevel), closeAfter);
  }

  function changeQuery(value: string) {
    onPreview(null);
    setQuery(value);
    setSearchExpanded(undefined);
  }

  function selectProvider(id: string) {
    onPreview(null);
    setProvider(id);
  }

  const clear = query ? (
    <Button
      variant="ghost"
      size="icon-sm"
      type="button"
      aria-label="Clear search"
      onKeyDown={(event) => {
        if (event.key === "Enter") event.stopPropagation();
      }}
      disabled={busy}
      className={cn("absolute top-1/2 right-1 -translate-y-1/2", mobile && "min-h-11 min-w-11")}
      onClick={() => {
        changeQuery("");
        searchRef.current?.focus();
      }}
    >
      <X aria-hidden />
    </Button>
  ) : null;

  const count = (n: number) => <span className="shrink-0 text-xs tabular-nums">{n}</span>;

  const empty = (
    <p role="status" className="px-3 py-6 text-center text-xs text-muted-foreground">
      No models match “{query.trim()}”.
    </p>
  );

  const noModels = (group: Group) => (
    <p className="px-2 py-1 text-xs text-muted-foreground">
      No models.{" "}
      {group.error
        ? "Fix the listing error on Providers, or enter model IDs there."
        : "Check the provider on Providers."}
    </p>
  );

  function modelDetails(model: Model, group: Group, withLogo: boolean) {
    const context = formatContextWindow(model.contextWindow);
    const checked = modelKey(model) === effectiveCurrent;
    const saving = !!pending && modelKey(pending) === modelKey(model);

    return (
      <>
        {withLogo ? <ProviderLogo kind={providerKind(group)} className="size-4 shrink-0" /> : null}
        <span className="min-w-0 flex-1 truncate" title={`${model.name} (${model.id})`}>
          {model.name}
        </span>
        {model.reasoning ? <Sparkles role="img" aria-label="Reasoning" className="size-4 shrink-0" /> : null}
        {model.input.includes("image") ? (
          <Eye role="img" aria-label="Vision" className="size-4 shrink-0" />
        ) : null}
        {context ? (
          <span className="shrink-0 rounded-full bg-muted px-1.5 font-mono text-xs text-muted-foreground tabular-nums">
            {context}
          </span>
        ) : null}
        <Mark checked={checked} saving={saving} />
        {mobile && checked ? <Check className="size-4 shrink-0" aria-hidden /> : null}
      </>
    );
  }

  const levels: ThinkingLevel[] = ["", ...(targetModel?.thinkingLevels ?? [])];
  const isTargetCurrent = Boolean(targetModel && modelKey(targetModel) === effectiveCurrent);
  const resolvedTargetLevel = targetModel ? resolveThinkingLevel(targetModel, effectiveLevel) : "";
  const resolvedIndex = Math.max(0, levels.indexOf(resolvedTargetLevel));

  const footer = (
    <div
      className={cn(
        "shrink-0 border-t border-border bg-popover",
        mobile && "pb-[env(safe-area-inset-bottom)]",
      )}
    >
      {supportsThinking ? (
        <section aria-label="Thinking level" className="px-3 py-2.5">
          {override && !effectiveCurrent && !activePreview ? (
            <p className="text-xs text-muted-foreground">Following bot default</p>
          ) : targetModel?.reasoning && targetModel.thinkingLevels.length > 0 ? (
            <ThinkingLevelSlider
              model={targetModel}
              levels={levels}
              resolvedIndex={resolvedIndex}
              isCurrentModel={isTargetCurrent}
              busy={busy}
              mobile={mobile}
              onDragChange={onDraggingThinking}
              onCommit={(chosenModel, chosenLevel) => {
                onPreview(chosenModel);
                pick(chosenModel, chosenLevel, false);
              }}
            />
          ) : targetModel ? (
            <p className="text-xs text-muted-foreground">This model does not use thinking effort</p>
          ) : null}
        </section>
      ) : null}
      {dirty ? (
        <p className="px-3 py-2 text-xs text-muted-foreground">
          Your unsaved instructions stay as a draft. A model change does not save or discard them.
        </p>
      ) : null}
      {error ? (
        <div className="p-2">
          <Failure title="The model did not change" error={error} />
        </div>
      ) : null}
    </div>
  );

  if (mobile)
    return (
      <>
        <div className="shrink-0 px-2">
          <div className="relative">
            <Search
              aria-hidden
              className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
            />
            <Input
              ref={searchRef}
              aria-label="Search models"
              placeholder="Search providers and models"
              value={query}
              onChange={(event) => changeQuery(event.target.value)}
              disabled={busy}
              className={cn("min-h-11 pl-8 text-base", query && "pr-12")}
            />
            {clear}
          </div>
        </div>
        <div className="flex min-h-11 shrink-0 items-center justify-between gap-2 border-b border-border px-3 text-xs text-muted-foreground">
          <span className="tabular-nums">
            {shown.reduce((total, group) => total + group.models.length, 0)} models
          </span>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="min-h-11"
            disabled={busy || !shown.length}
            onClick={() => setOpenIds(allOpen ? [] : shownIds)}
          >
            {allOpen ? "Collapse all" : "Expand all"}
          </Button>
        </div>
        <div className="dex-scroll-fade-host relative flex min-h-0 flex-1 flex-col">
          <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1.5">
            <div>
              {allowDefault ? (
                <div role="listbox" aria-label="Default model">
                  <Button
                    variant="ghost"
                    type="button"
                    role="option"
                    aria-selected={!effectiveCurrent}
                    data-checked={!effectiveCurrent}
                    disabled={busy}
                    className={cn(modelRow, "min-h-11 justify-start")}
                    onClick={() => pick(null, "", true)}
                  >
                    <span className="min-w-0 flex-1 truncate">{defaultLabel}</span>
                    <Mark checked={!effectiveCurrent} saving={pending === null} />
                    {!effectiveCurrent ? <Check aria-hidden /> : null}
                  </Button>
                </div>
              ) : null}
              {shown.length === 0
                ? empty
                : shown.map((group) => {
                    const isOpen = openIds.includes(group.id);
                    const active = group.id === chosen?.provider;

                    return (
                      <div key={group.id}>
                        <Button
                          type="button"
                          variant="ghost"
                          aria-expanded={isOpen}
                          disabled={busy}
                          className={cn(providerRow, "min-h-12 px-2")}
                          onClick={() =>
                            setOpenIds(
                              isOpen ? openIds.filter((id) => id !== group.id) : [...openIds, group.id],
                            )
                          }
                        >
                          <ProviderLogo kind={providerKind(group)} className="size-4 shrink-0" />
                          <span className="min-w-0 flex-1 truncate text-left">{group.name}</span>
                          {group.error ? (
                            <Badge variant="destructive" title={group.error}>
                              Model listing failed
                            </Badge>
                          ) : active ? (
                            <span
                              role="img"
                              aria-label="Current provider"
                              className="size-2 shrink-0 rounded-full bg-green-solid"
                            />
                          ) : null}
                          {count(group.models.length)}
                          <ChevronDown
                            aria-hidden
                            className={cn("size-4 shrink-0", !isOpen && "-rotate-90")}
                          />
                        </Button>
                        {isOpen ? (
                          <div
                            role="listbox"
                            aria-label={`${group.name} models`}
                            className="ml-3.5 flex flex-col gap-0.5 border-l border-border pl-2.5"
                          >
                            {group.models.length === 0
                              ? noModels(group)
                              : group.models.map((model) => (
                                  <Button
                                    key={modelKey(model)}
                                    variant="ghost"
                                    type="button"
                                    role="option"
                                    aria-selected={modelKey(model) === effectiveCurrent}
                                    data-checked={modelKey(model) === effectiveCurrent}
                                    disabled={busy}
                                    className={cn(modelRow, "min-h-11 justify-start")}
                                    onClick={() => pickRow(model)}
                                  >
                                    {modelDetails(model, group, false)}
                                  </Button>
                                ))}
                          </div>
                        ) : null}
                      </div>
                    );
                  })}
            </div>
          </div>
          <ScrollFadeOverlay visible={fade} surface="popover" edge="bottom" />
        </div>
        {footer}
      </>
    );

  return (
    <>
      <Command
        shouldFilter={false}
        value={highlighted}
        className="min-h-0 flex-1 rounded-none p-0"
        onKeyDown={(event) => {
          if (
            event.target !== searchRef.current ||
            !["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)
          )
            return;

          const model = visibleModels.find((item) => modelKey(item) === highlighted);

          if (model) onPreview(model);

          keyboardPreview.current = true;
          queueMicrotask(() => {
            keyboardPreview.current = false;
          });
        }}
        onValueChange={(value) => {
          setHighlighted(value);

          if (!keyboardPreview.current) return;

          const model = visibleModels.find((item) => modelKey(item) === value);

          if (model) onPreview(model);
        }}
      >
        <div className="relative shrink-0 border-b border-border p-1 [&_[data-slot=input-group]]:border-input [&_[data-slot=input-group]]:bg-popover">
          <CommandInput
            ref={searchRef}
            autoFocus
            aria-label="Search models"
            placeholder="Search providers and models"
            disabled={busy}
            value={query}
            onValueChange={changeQuery}
            className={cn("text-foreground placeholder:text-muted-foreground", query && "pr-10")}
          />
          {clear}
        </div>
        <div className="flex min-h-0 flex-1 overflow-hidden">
          <nav
            aria-label="Model providers"
            onKeyDown={(event) => {
              if (event.key === "Enter") event.stopPropagation();
            }}
            className="flex w-44 shrink-0 flex-col gap-0.5 overflow-y-auto border-r border-border p-1.5"
          >
            <Button
              type="button"
              variant="ghost"
              size="sm"
              aria-pressed={!provider}
              disabled={busy}
              onClick={() => selectProvider("")}
              className={cn(providerRow, "shrink-0")}
            >
              <span className="min-w-0 flex-1 truncate text-left">All providers</span>
              {count(all.length)}
            </Button>
            {providers.map((group) => (
              <Button
                key={group.id}
                type="button"
                variant="ghost"
                size="sm"
                aria-pressed={provider === group.id}
                disabled={busy}
                onClick={() => selectProvider(group.id)}
                className={cn(providerRow, "shrink-0")}
                title={group.name}
              >
                <ProviderLogo kind={providerKind(group)} className="size-4 shrink-0" />
                <span className="min-w-0 flex-1 truncate text-left">{group.name}</span>
                {group.error ? (
                  <span
                    role="img"
                    aria-label="Model listing failed"
                    title={group.error}
                    className="size-2 shrink-0 rounded-full bg-red-solid"
                  />
                ) : (
                  count(group.models.length)
                )}
              </Button>
            ))}
          </nav>
          <CommandList className="max-h-none min-w-0 flex-1 overscroll-contain p-1">
            {allowDefault ? (
              <CommandItem
                value="default"
                data-checked={!effectiveCurrent}
                disabled={busy}
                onSelect={() => pick(null, "", true)}
                className={cn(modelRow, "min-h-8 py-1")}
              >
                <span className="min-w-0 flex-1 truncate">{defaultLabel}</span>
                <Mark checked={!effectiveCurrent} saving={pending === null} />
              </CommandItem>
            ) : null}
            {shown.length === 0
              ? empty
              : shown.map((group) => (
                  <CommandGroup
                    key={group.id}
                    className="p-0 pb-1"
                    heading={
                      <span className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                        {!provider ? (
                          <ProviderLogo kind={providerKind(group)} className="size-3.5 shrink-0" />
                        ) : null}
                        <span>{group.name}</span>
                        {group.error ? <Badge variant="destructive">Model listing failed</Badge> : null}
                      </span>
                    }
                  >
                    {group.models.length === 0
                      ? noModels(group)
                      : group.models.map((model) => (
                          <CommandItem
                            key={modelKey(model)}
                            value={modelKey(model)}
                            data-checked={modelKey(model) === effectiveCurrent}
                            disabled={busy}
                            onMouseEnter={() => onPreview(model)}
                            onSelect={() => pickRow(model)}
                            className={cn(modelRow, "min-h-8 py-1 dex-touch-row")}
                          >
                            {modelDetails(model, group, !provider)}
                          </CommandItem>
                        ))}
                  </CommandGroup>
                ))}
          </CommandList>
        </div>
      </Command>
      {footer}
    </>
  );
}

/** The stock desktop item draws its check from data-checked. */
function Mark({ checked, saving }: { checked: boolean; saving: boolean }) {
  return (
    <>
      {checked ? <span className="sr-only">(current)</span> : null}
      {saving ? (
        <>
          <Spinner />
          <span className="sr-only">Saving</span>
        </>
      ) : null}
    </>
  );
}
