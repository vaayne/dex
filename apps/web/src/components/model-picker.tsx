import { instructionsDirty } from "../lib/instructions";
import { useBotId } from "../lib/bot-scope";
import { AdaptiveOverlay } from "./dialog";
import { useState, type ReactElement } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  getBotOptions,
  getSettingsOptions,
  listModelsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Model, Settings, ThinkingLevel } from "../api/generated/types.gen";
import { saveModel, thinkingNames } from "../lib/bot";
import { useApp } from "../lib/app-state";
import { useNativeBackOverlay } from "../lib/native-host";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";
import { Command, CommandInput, CommandList, CommandGroup, CommandItem } from "./ui/command";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Failure, Spinner } from "./feedback";

type Group = { id: string; name: string; error?: string; models: Model[] };

const byName = (a: { name: string; id: string }, b: { name: string; id: string }) =>
  a.name.localeCompare(b.name, undefined, { sensitivity: "base" }) || a.id.localeCompare(b.id);

// Every saved provider gets a group, also one without models. Models of a provider that is not
// saved (the faux provider in tests) get a group too. Groups and models sort by name, then ID.
function groups(settings: Settings, models: Model[]): Group[] {
  const byProvider = new Map<string, Group>();

  for (const { id, name, error } of settings.providers) byProvider.set(id, { id, name, error, models: [] });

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
function search(list: Group[], query: string): Group[] {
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

// For a reasoning model, choose its level before saving the Bot. The list stays open
// with the error when the save fails. Without override, the list sets the bot's model.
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

  const save = useMutation({
    mutationFn: ({ model, level }: { model: Model | null; level: ThinkingLevel }) =>
      override
        ? override.save(model, level)
        : model
          ? saveModel(botId, model.provider, model.id, level)
          : Promise.resolve(),
    onSuccess: (_, { model }) => {
      setOpen(false);

      if (!override && model) notify(`The bot model is now ${model.name}. It applies from the next message.`);
    },
  });

  const [sheet, setSheet] = useState(false);
  useNativeBackOverlay(open && !sheet, () => {
    if (!save.isPending) setOpen(false);
  });
  const title = label ?? (override ? "Session model" : "Bot model");

  const list = (
    <ModelList
      override={override}
      pending={save.isPending ? save.variables?.model : undefined}
      error={save.isError ? save.error : undefined}
      onPick={(model, current, level = "") => {
        if (!current) save.mutate({ model, level });
        else setOpen(false);
      }}
      onLeave={() => setOpen(false)}
    />
  );

  return (
    <Popover
      open={open && !sheet}
      onOpenChange={(next, details) => {
        // The save result shows in the list, so it stays open until the save ends.
        if (save.isPending) return;

        if (next) {
          const small = globalThis.matchMedia?.("(width < 40rem)").matches ?? false;
          setSheet(small);
          save.reset();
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
      {sheet && open ? (
        <AdaptiveOverlay
          title={title}
          pending={save.isPending}
          onClose={() => setOpen(false)}
          finalFocus={() => anchor}
          footer={
            <Button variant="ghost" type="button" disabled={save.isPending} onClick={() => setOpen(false)}>
              Cancel
            </Button>
          }
        >
          <div className="flex max-h-[55dvh] min-h-0 flex-col">{list}</div>
        </AdaptiveOverlay>
      ) : (
        <PopoverContent
          anchor={anchor ?? undefined}
          style={anchor ? { width: "min(560px, var(--anchor-width))" } : undefined}
          align={anchor ? "end" : "start"}
          side={side}
          sideOffset={6}
          aria-label={title}
          className="z-[60] flex max-h-[min(320px,var(--available-height))] w-[560px] max-w-[calc(100vw-1rem)] flex-col gap-0 overflow-hidden rounded-xl bg-card p-0 shadow-raised outline-none"
        >
          {list}
        </PopoverContent>
      )}
    </Popover>
  );
}

function ModelList({
  override,
  pending,
  error,
  onPick,
  onLeave,
}: {
  override?: ModelOverride;
  // undefined: no save runs; null: the save of "Use default" runs.
  pending?: Model | null;
  error?: unknown;
  onPick: (model: Model | null, current: boolean, level?: ThinkingLevel) => void;
  onLeave: () => void;
}) {
  const botId = useBotId();
  const settings = useQuery(getSettingsOptions());

  const botQuery = useQuery({
    ...getBotOptions({ path: { botId } }),
    enabled: !override,
  });

  const models = useQuery({ ...listModelsOptions(), refetchOnMount: "always" });
  const { draft } = useApp();
  const [query, setQuery] = useState("");
  const [candidate, setCandidate] = useState<Model | null>(null);
  const [provider, setProvider] = useState("");
  const bot = override ? undefined : botQuery.data;
  const chosen = override ? override.value : bot?.modelId ? bot : null;
  const current = chosen ? `${chosen.provider}/${chosen.modelId}` : "";
  const all = models.data?.models ?? [];
  const dirty = !override && instructionsDirty(draft, bot);
  const busy = pending !== undefined;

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

  if (candidate) {
    const levels: ThinkingLevel[] = ["", ...candidate.thinkingLevels];

    return (
      <>
        <div className="flex items-center gap-2 p-2">
          <Button
            type="button"
            autoFocus
            variant="ghost"
            size="sm"
            className="max-sm:min-h-11"
            disabled={busy}
            onClick={() => setCandidate(null)}
          >
            Back
          </Button>
          <span className="truncate">{candidate.name}</span>
        </div>
        <section aria-label="Thinking level" className="overflow-y-auto border-t border-border p-2">
          <p className="mb-1 text-xs text-muted-foreground">Thinking</p>
          <div className="flex flex-wrap gap-1">
            {levels.map((level) => (
              <Button
                key={level}
                type="button"
                variant="ghost"
                size="sm"
                data-value={level || "default"}
                aria-pressed={
                  current === candidate.provider + "/" + candidate.id &&
                  (override?.thinkingLevel ?? bot?.thinkingLevel ?? "") === level
                }
                disabled={busy}
                className="aria-pressed:bg-accent max-sm:min-h-11 pointer-coarse:min-h-11"
                onClick={() => onPick(candidate, false, level)}
              >
                {level ? thinkingNames[level] : "Default"}
              </Button>
            ))}
          </div>
        </section>
        {error ? <Failure title="The model did not change" error={error} /> : null}
      </>
    );
  }

  const providers = groups(settings.data, all);
  const allowDefault = override && override.allowDefault !== false;

  const shown = search(
    providers.filter((group) => !provider || group.id === provider),
    query,
  );

  return (
    <>
      <div className="flex min-h-0 flex-1 overflow-hidden max-sm:min-h-[min(50dvh,24rem)]">
        <nav
          aria-label="Model providers"
          className="hidden w-36 shrink-0 flex-col gap-0.5 overflow-y-auto border-r border-border p-1.5 sm:flex"
        >
          <Button
            variant="ghost"
            size="sm"
            aria-pressed={!provider}
            disabled={busy}
            onClick={() => setProvider("")}
            className="w-full justify-start truncate aria-pressed:bg-accent"
          >
            All providers
          </Button>
          {providers.map((group) => (
            <Button
              key={group.id}
              variant="ghost"
              size="sm"
              aria-pressed={provider === group.id}
              disabled={busy}
              onClick={() => setProvider(group.id)}
              className="w-full min-w-0 justify-start aria-pressed:bg-accent"
              title={group.name}
            >
              <span className="truncate">{group.name}</span>
            </Button>
          ))}
        </nav>
        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          <select
            aria-label="Provider"
            value={provider}
            disabled={busy}
            onChange={(event) => setProvider(event.target.value)}
            className="h-11 w-full min-w-0 shrink-0 truncate border-b border-border bg-card px-2 text-xs sm:hidden"
          >
            <option value="">All providers</option>
            {providers.map((group) => (
              <option key={group.id} value={group.id}>
                {group.name}
              </option>
            ))}
          </select>
          {/* The list is already filtered and sorted; cmdk only handles the keyboard. */}
          <Command
            shouldFilter={false}
            className="flex min-h-0 flex-1 flex-col max-sm:[&_[data-slot=input-group]]:h-11"
          >
            <CommandInput
              autoFocus
              aria-label="Search models"
              placeholder="Search providers and models"
              value={query}
              onValueChange={setQuery}
              className="text-sm max-sm:text-base text-foreground placeholder:text-muted-foreground"
            />
            {/* The popover limits the height; the stock max-h-72 would cut the list shorter. */}
            <CommandList className="max-h-none min-h-0 flex-1 overscroll-contain p-1">
              {allowDefault && !query.trim() ? (
                <CommandItem
                  value="default"
                  data-checked={!current}
                  disabled={busy}
                  onSelect={() => onPick(null, !current && !override.thinkingLevel)}
                  className="mb-1 flex h-8 max-sm:min-h-11 pointer-coarse:min-h-11 w-full min-w-0 items-center gap-2 rounded-md px-2 text-left transition-colors duration-100 data-[disabled=true]:cursor-wait data-[selected=true]:bg-accent"
                >
                  <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
                    {override.clearLabel ?? `Use default (${override.defaultName})`}
                  </span>
                  <Mark checked={!current} saving={pending === null} />
                </CommandItem>
              ) : null}
              {!shown.length ? (
                <p role="status" className="px-3 py-6 text-center text-xs text-muted-foreground">
                  No models match “{query.trim()}”.
                </p>
              ) : (
                shown.map((group) => (
                  <CommandGroup
                    key={group.id}
                    className="pb-1"
                    heading={
                      <span className="flex flex-wrap items-center gap-1.5 px-2 pt-2 pb-1 text-xs font-medium text-muted-foreground">
                        <span className="text-muted-foreground">{group.name}</span>
                        {group.error ? <Badge variant="destructive">Model listing failed</Badge> : null}
                      </span>
                    }
                  >
                    {!group.models.length ? (
                      <p className="px-2 pb-1 text-xs text-muted-foreground">
                        No models.{" "}
                        {group.error
                          ? "Fix the listing error on Providers, or enter model IDs there."
                          : "Check the provider on Providers."}
                      </p>
                    ) : (
                      group.models.map((m) => {
                        const value = `${m.provider}/${m.id}`;
                        const checked = value === current;
                        const saving = !!pending && `${pending.provider}/${pending.id}` === value;

                        return (
                          <CommandItem
                            key={value}
                            value={value}
                            data-checked={checked}
                            disabled={busy}
                            onSelect={() =>
                              m.reasoning &&
                              m.thinkingLevels.length &&
                              (!override || override.thinkingLevel !== undefined)
                                ? setCandidate(m)
                                : onPick(m, checked)
                            }
                            className="flex h-8 max-sm:min-h-11 pointer-coarse:min-h-11 w-full min-w-0 items-center gap-2 rounded-md px-2 text-left transition-colors duration-100 data-[disabled=true]:cursor-wait data-[selected=true]:bg-accent"
                          >
                            <span
                              className="min-w-0 flex-1 truncate text-xs font-medium text-foreground"
                              title={`${m.name} (${m.id})`}
                            >
                              {m.name}
                            </span>
                            <Mark checked={checked} saving={saving} />
                          </CommandItem>
                        );
                      })
                    )}
                  </CommandGroup>
                ))
              )}
            </CommandList>
            {dirty ? (
              <p className="shrink-0 border-t border-border px-3 py-2 text-xs text-muted-foreground">
                Your unsaved instructions stay as a draft. A model change does not save or discard them.
              </p>
            ) : null}
            {error ? (
              <div className="shrink-0 border-t border-border p-2">
                <Failure title="The model did not change" error={error} />
              </div>
            ) : null}
          </Command>
        </div>
      </div>
    </>
  );
}

/** The stock item draws the check from data-checked; this adds the saving state and screen reader text. */
export function Mark({ checked, saving }: { checked: boolean; saving: boolean }) {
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
