import { useRef, useState, type CSSProperties, type ReactElement } from "react";
import { Link, useLocation } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Check, ChevronDown, Eye, Search, Sparkles, X } from "lucide-react";
import {
  getBotOptions,
  getSettingsOptions,
  listModelsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Model, Settings, ThinkingLevel } from "../api/generated/types.gen";
import { useApp } from "../lib/app-state";
import { findModelChoice, saveModel, thinkingNames } from "../lib/bot";
import { useBotId } from "../lib/bot-scope";
import { instructionsDirty } from "../lib/instructions";
import { useNativeBackOverlay } from "../lib/native-host";
import { settingsReturnState } from "../lib/project-navigation";
import { cn } from "../lib/utils";
import {
  composerPopoverContentClassName,
  findComposerAnchor,
  isComposerSheetViewport,
} from "./composer-popover";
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

// Keep empty entries so users can see when a provider or group has no models.
export function modelGroups(settings: Settings, models: Model[]): Group[] {
  const byProvider = new Map<string, Group>();

  for (const { id, name, args, error } of settings.providers)
    byProvider.set(id, { id, name, args, error, models: [] });

  for (const { runtime, members } of settings.providerGroups) {
    const [id] = members;

    if (!id) continue;

    const error = members.map((member) => byProvider.get(member)?.error).find(Boolean);

    for (const member of members) byProvider.delete(member);
    byProvider.set(id, { id, name: `${runtime} group`, args: runtime, error, models: [] });
  }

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
 * Maps a pointer X coordinate along a horizontal thinking slider rail (`0%..100%`) to a clamped
 * continuous stop position (`0..count-1`) and snapped stop index.
 */
export function thinkingSliderPosition(
  clientX: number,
  rect: { left: number; width: number },
  count: number,
) {
  if (count <= 1 || rect.width <= 0) return { rawPos: 0, index: 0 };

  const ratio = Math.min(1, Math.max(0, (clientX - rect.left) / rect.width));
  const rawPos = ratio * (count - 1);

  return { rawPos, index: Math.round(rawPos) };
}

export function thinkingStopLabel(level: ThinkingLevel, count: number): string {
  if (count >= 6) {
    if (level === "xhigh") return "XHigh";

    if (level === "minimal") return "Min";
  }

  if (count >= 7 && level === "medium") return "Med";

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
  const [pinnedModel, setPinnedModel] = useState<Model | null>(null);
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
      pinnedModel={pinnedModel}
      onPreview={(model) => {
        if (pinnedModel && model) return;
        setPreviewModel(model);
      }}
      onPin={setPinnedModel}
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
          const small = isComposerSheetViewport();
          setSheet(small);
          save.reset();
          setPreviewModel(null);
          setPinnedModel(null);
          draggingThinkingRef.current = false;
          setAnchor(
            small && details.trigger instanceof HTMLElement
              ? details.trigger
              : findComposerAnchor(details.trigger),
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
          align={anchor ? "center" : "start"}
          side={anchor ? "top" : side}
          sideOffset={6}
          aria-label={title}
          onMouseLeave={() => {
            if (!draggingThinkingRef.current) setPreviewModel(null);
          }}
          className={
            anchor
              ? composerPopoverContentClassName
              : "z-[60] flex max-h-[min(460px,65dvh,var(--available-height))] w-[540px] max-w-[calc(100dvw-1rem)] flex-col gap-0 overflow-hidden rounded-2xl bg-popover p-0 shadow-raised outline-none focus-visible:ring-2 focus-visible:ring-ring"
          }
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
  startX: number;
  moved: boolean;
  clickedStop?: number;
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
  const railRef = useRef<HTMLDivElement>(null);
  const dragRef = useRef<ThinkingDragState | null>(null);
  const [dragVisual, setDragVisual] = useState<ThinkingDragState | null>(null);

  const activeModel = dragVisual?.model ?? model;
  const activeLevels = dragVisual?.levels ?? levels;
  const maxIndex = Math.max(0, activeLevels.length - 1);
  const activeIndex = dragVisual ? dragVisual.index : Math.max(0, Math.min(maxIndex, resolvedIndex));
  const thumbPos = dragVisual ? dragVisual.rawPos : activeIndex;
  const sliderRatio = maxIndex > 0 ? thumbPos / maxIndex : 0;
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
    const rect = railRef.current?.getBoundingClientRect();

    return thinkingSliderPosition(clientX, rect ?? { left: 0, width: 0 }, count);
  }

  function stopIndexFromTarget(target: EventTarget | null, count: number): number | undefined {
    if (!(target instanceof Element)) return undefined;

    const raw = target.closest("[data-stop-index]")?.getAttribute("data-stop-index");

    if (raw === null || raw === undefined) return undefined;

    const parsed = Number(raw);

    return Number.isInteger(parsed) && parsed >= 0 && parsed < count ? parsed : undefined;
  }

  // SAFETY: CSSProperties omits custom property keys, while React passes --* keys directly to inline styles.
  const railStyle = {
    "--dex-slider-ratio": sliderRatio,
  } as CSSProperties;

  return (
    <div className="flex flex-col gap-1">
      <div className="flex min-w-0 items-center justify-between gap-2 text-xs">
        <p className="min-w-0 truncate text-muted-foreground">
          <strong className="font-medium text-foreground">Thinking</strong> · {activeModel.name}
        </p>
        <span
          data-testid="thinking-level-value"
          className={cn(
            "shrink-0 rounded-full px-2 py-0.5 font-mono text-xs font-medium tabular-nums",
            highlighted
              ? "bg-sidebar-accent text-sidebar-accent-foreground"
              : "bg-muted text-muted-foreground",
          )}
        >
          {activeLabel}
        </span>
      </div>
      <div
        role="slider"
        tabIndex={busy ? -1 : 0}
        aria-label={`Thinking level for ${activeModel.name}`}
        aria-orientation="horizontal"
        aria-valuemin={0}
        aria-valuemax={maxIndex}
        aria-valuenow={activeIndex}
        aria-valuetext={activeLabel}
        aria-disabled={busy || undefined}
        data-dragging={dragging || undefined}
        data-testid="thinking-level-slider"
        className={cn(
          "dex-thinking-track group/slider relative rounded-xl px-3 outline-none focus-visible:ring-2 focus-visible:ring-ring",
          dragging ? "cursor-grabbing" : "cursor-grab",
          mobile ? "py-2.5" : "py-2",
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

          const clickedStop = stopIndexFromTarget(event.target, levels.length);

          const pos =
            clickedStop !== undefined
              ? { rawPos: clickedStop, index: clickedStop }
              : locate(event.clientX, levels.length);

          const next: ThinkingDragState = {
            pointerId: event.pointerId,
            model,
            levels,
            index: pos.index,
            rawPos: pos.rawPos,
            startX: event.clientX,
            moved: false,
            clickedStop,
          };

          dragRef.current = next;
          setDragVisual(next);
          onDragChange(true);
        }}
        onPointerMove={(event) => {
          const current = dragRef.current;

          if (!current || current.pointerId !== event.pointerId) return;

          if (!current.moved && Math.abs(event.clientX - current.startX) < 4) return;

          current.moved = true;
          const { rawPos, index } = locate(event.clientX, current.levels.length);

          current.rawPos = rawPos;
          current.index = index;
          setDragVisual({ ...current });
        }}
        onPointerUp={(event) => {
          const current = dragRef.current;

          if (!current || current.pointerId !== event.pointerId) return;

          const finalIndex =
            !current.moved && current.clickedStop !== undefined
              ? current.clickedStop
              : locate(event.clientX, current.levels.length).index;

          const chosenModel = current.model;
          const chosenLevel = current.levels[finalIndex] ?? "";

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

          let nextIndex: number | undefined;

          switch (event.key) {
            case "ArrowRight":
            case "ArrowUp":
              nextIndex = Math.min(maxIndex, activeIndex + 1);
              break;
            case "ArrowLeft":
            case "ArrowDown":
              nextIndex = Math.max(0, activeIndex - 1);
              break;
            case "Home":
              nextIndex = 0;
              break;
            case "End":
              nextIndex = maxIndex;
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
          ref={railRef}
          style={railStyle}
          data-testid="thinking-level-rail"
          className={cn("relative flex items-center", mobile ? "h-7" : "h-6")}
        >
          <div className="relative h-1.5 w-full overflow-hidden rounded-full bg-border">
            <span
              aria-hidden
              data-testid="thinking-level-fill"
              className={cn(
                "dex-thinking-fill absolute inset-0 rounded-full",
                highlighted ? "bg-primary" : "bg-primary/60",
              )}
            />
          </div>
          {activeLevels.map((level, index) => {
            const stopRatio = maxIndex > 0 ? index / maxIndex : 0;
            const filled = index <= activeIndex;

            // SAFETY: CSSProperties omits custom property keys, while React passes --* keys directly to inline styles.
            const tickStyle = { "--dex-stop-ratio": stopRatio } as CSSProperties;

            return (
              <span
                key={`tick-${level || "default"}`}
                aria-hidden
                style={tickStyle}
                data-stop-index={index}
                data-filled={filled || undefined}
                className={cn(
                  "dex-thinking-stop pointer-events-none absolute top-1/2 size-2 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-popover transition-colors duration-150",
                  filled ? (highlighted ? "bg-primary" : "bg-primary/60") : "bg-muted-foreground/60",
                )}
              />
            );
          })}
          <div aria-hidden className="dex-thinking-knob-anchor pointer-events-none absolute inset-0">
            <span
              data-dragging={dragging || undefined}
              data-testid="thinking-level-thumb"
              className={cn(
                "dex-thinking-knob absolute top-1/2 left-0 rounded-full border-2",
                mobile ? "size-6" : "size-5",
                highlighted ? "border-primary" : "border-primary/70",
                dragging && "ring-4 ring-primary/20",
              )}
            />
          </div>
        </div>
        <div className="relative mt-2 h-4">
          {activeLevels.map((level, index) => {
            const stopRatio = maxIndex > 0 ? index / maxIndex : 0;
            const selected = index === activeIndex;
            const fullName = thinkingNames[level];
            const first = index === 0;
            const last = index === maxIndex;

            // SAFETY: CSSProperties omits custom property keys, while React passes --* keys directly to inline styles.
            const labelStyle =
              first || last ? undefined : ({ "--dex-stop-ratio": stopRatio } as CSSProperties);

            return (
              <span
                key={level || "default"}
                aria-hidden
                style={labelStyle}
                data-value={level || "default"}
                data-stop-index={index}
                data-active={selected || undefined}
                title={fullName}
                className={cn(
                  "absolute top-0 cursor-pointer text-xs leading-4 whitespace-nowrap transition-colors duration-150",
                  first
                    ? "left-0 text-left"
                    : last
                      ? "right-0 text-right"
                      : "dex-thinking-stop -translate-x-1/2 text-center",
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
  pinnedModel,
  onPreview,
  onPin,
  onDraggingThinking,
  pendingPick,
  error,
  onPick,
  onLeave,
}: {
  override?: ModelOverride;
  mobile: boolean;
  previewModel: Model | null;
  pinnedModel: Model | null;
  onPreview: (model: Model | null) => void;
  onPin: (model: Model | null) => void;
  onDraggingThinking: (dragging: boolean) => void;
  pendingPick?: ModelPick;
  error?: unknown;
  onPick: (pick: ModelPick, sameSelection: boolean) => void;
  onLeave: () => void;
}) {
  const { pathname, href } = useLocation({
    select: (location) => ({ pathname: location.pathname, href: location.href }),
  });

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
  const currentLevel = override?.thinkingLevel ?? bot?.thinkingLevel ?? "";
  const all = models.data?.models ?? [];
  const savedChoice = chosen ? findModelChoice(all, chosen.provider, chosen.modelId) : undefined;
  const current = savedChoice ? modelKey(savedChoice) : chosen ? `${chosen.provider}/${chosen.modelId}` : "";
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
          state={settingsReturnState(pathname, href)}
          onClick={onLeave}
        >
          Add a provider
        </Link>{" "}
        to see its models.
      </p>
    );

  const providers = modelGroups(settings.data, all);
  const searching = Boolean(query.trim());
  const activeProvider = savedChoice?.provider ?? chosen?.provider;

  const shown = searchModelGroups(
    providers.filter((group) => mobile || !provider || group.id === provider),
    query,
  );

  const visibleModels = shown.flatMap((group) => group.models);

  const activePreview =
    previewModel && visibleModels.some((model) => modelKey(model) === modelKey(previewModel))
      ? previewModel
      : null;

  const targetModel = pinnedModel ?? activePreview ?? currentModel;

  const shownIds = shown.map(({ id }) => id);

  const openIds = searching
    ? (searchExpanded ?? shownIds)
    : (expanded ?? defaultExpandedProviders(providers, activeProvider));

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

    onPin(closeAfter ? null : model);
    onPreview(closeAfter ? null : model);

    pick(model, closeAfter ? "" : resolveThinkingLevel(model, currentLevel), closeAfter);
  }

  function changeQuery(value: string) {
    onPin(null);
    onPreview(null);
    setQuery(value);
    setSearchExpanded(undefined);
  }

  function selectProvider(id: string) {
    onPin(null);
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
                onPin(chosenModel);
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
                    const active = group.id === activeProvider;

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
