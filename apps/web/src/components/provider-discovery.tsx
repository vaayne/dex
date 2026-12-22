import { useState } from "react";
import { useQueries } from "@tanstack/react-query";
import { ChevronRight, Terminal } from "lucide-react";
import type { Runner, Settings } from "../api/generated/types.gen";
import { oarRuntimeOptions, runtimeName } from "./cli-provider-picker";
import { Input } from "./form";
import { ProviderLogo, providerKind } from "./provider-logo";
import { Button } from "./ui/button";

export type ProviderChoice =
  | { kind: "builtin"; id: string; name: string }
  | { kind: "custom"; name: string }
  | { kind: "oar"; runnerId: string; runnerName: string; runtime: string; name: string };

export const customHttp = { kind: "custom", name: "Custom HTTP" } as const;

const popular = ["anthropic", "openai", "google", "openrouter", "deepseek"];

export function availableBuiltins(settings: Settings): ProviderChoice[] {
  return settings.builtins
    .filter((item) => !settings.providers.some((provider) => provider.id === item.id))
    .map((item) => ({ kind: "builtin", id: item.id, name: item.name }));
}

export function useDiscoveredProviders(settings: Settings | undefined, runners: Runner[]) {
  const online = settings
    ? [{ id: "local", name: "Local" }, ...runners.filter((r) => r.kind === "runner" && r.runner?.online)]
    : [];

  const catalogs = useQueries({ queries: online.map(({ id }) => oarRuntimeOptions(id)) });

  return online.flatMap(({ id, name }, index) =>
    (catalogs[index]?.data ?? []).flatMap((runtime): ProviderChoice[] =>
      runtime.installation === "available" &&
      !settings?.providers.some(
        (provider) =>
          provider.api === "oar" && (provider.runnerId || "local") === id && provider.args === runtime.id,
      )
        ? [
            {
              kind: "oar",
              runnerId: id,
              runnerName: name,
              runtime: runtime.id,
              name: runtimeName(runtime.id),
            },
          ]
        : [],
    ),
  );
}

function choiceKey(choice: ProviderChoice) {
  if (choice.kind === "custom") return "custom";

  if (choice.kind === "builtin") return choice.id;

  return `${choice.runnerId}/${choice.runtime}`;
}

export function ConnectionLogo({ choice }: { choice: ProviderChoice }) {
  return (
    <ProviderLogo
      kind={
        choice.kind === "custom"
          ? "http"
          : providerKind({
              id: choice.kind === "builtin" ? choice.id : choice.runtime,
              name: choice.name,
            })
      }
      className="size-4 shrink-0"
    />
  );
}

export function QuickProviderConnect({
  settings,
  discovered,
  onChoose,
}: {
  settings: Settings;
  discovered: ProviderChoice[];
  onChoose: (choice: ProviderChoice) => void;
}) {
  const builtins = availableBuiltins(settings);

  const choices = [
    ...discovered,
    ...popular.flatMap((id) => builtins.filter((item) => item.kind === "builtin" && item.id === id)),
    customHttp,
  ];

  return (
    <section aria-label="Quick Connect" className="space-y-3">
      <h2 className="text-sm font-semibold">Quick Connect</h2>
      <div className="flex flex-wrap gap-2">
        {choices.map((choice) => (
          <Button
            key={choiceKey(choice)}
            size="sm"
            variant="outline"
            className="max-w-full max-sm:min-h-11 pointer-coarse:min-h-11"
            onClick={() => onChoose(choice)}
          >
            <ConnectionLogo choice={choice} />
            <span className="min-w-0 truncate">
              {choice.name}
              {choice.kind === "oar" ? ` · ${choice.runnerName}` : ""}
            </span>
          </Button>
        ))}
      </div>
    </section>
  );
}

export function ProviderLibrary({
  settings,
  discovered,
  onChoose,
  onBrowseCli,
}: {
  settings: Settings;
  discovered: ProviderChoice[];
  onChoose: (choice: ProviderChoice) => void;
  onBrowseCli: () => void;
}) {
  const [search, setSearch] = useState("");
  const needle = search.trim().toLowerCase();

  const matches = (item: ProviderChoice) =>
    [item.name, choiceKey(item), item.kind === "oar" ? item.runnerName : ""].some((value) =>
      value.toLowerCase().includes(needle),
    );

  const runners = discovered.filter(matches);
  const library = [...availableBuiltins(settings), customHttp].filter(matches);

  return (
    <div className="space-y-4">
      <Input
        type="search"
        aria-label="Search providers or Runners"
        placeholder="Search providers or Runners…"
        value={search}
        onChange={(event) => setSearch(event.target.value)}
      />
      <section aria-label="CLI providers" className="space-y-2">
        <h3 className="text-sm font-medium">CLI providers</h3>
        {runners.length ? (
          <ul className="divide-y divide-border overflow-hidden rounded-xl border border-border">
            {runners.map(
              (choice) =>
                choice.kind === "oar" && (
                  <li key={choiceKey(choice)}>
                    <Button
                      variant="ghost"
                      className="min-h-11 w-full justify-start rounded-none"
                      onClick={() => onChoose(choice)}
                    >
                      <ConnectionLogo choice={choice} />
                      <span className="min-w-0 flex-1 truncate text-left">
                        {choice.name} <span className="text-muted-foreground">· {choice.runnerName}</span>
                      </span>
                      <ChevronRight aria-hidden />
                    </Button>
                  </li>
                ),
            )}
          </ul>
        ) : null}
        <Button size="sm" variant="outline" className="max-sm:min-h-11" onClick={onBrowseCli}>
          <Terminal aria-hidden /> Browse CLI runtimes
        </Button>
      </section>
      {library.length ? (
        <section aria-label="Provider library" className="space-y-2">
          <h3 className="text-sm font-medium">Provider library</h3>
          <div className="grid grid-cols-2 gap-2">
            {library.map((choice) => (
              <Button
                key={choiceKey(choice)}
                variant="outline"
                className="min-h-11 justify-start"
                onClick={() => onChoose(choice)}
              >
                <ConnectionLogo choice={choice} />
                <span className="min-w-0 truncate">{choice.name}</span>
              </Button>
            ))}
          </div>
        </section>
      ) : runners.length ? null : (
        <p className="text-sm text-muted-foreground">No matching providers.</p>
      )}
    </div>
  );
}
