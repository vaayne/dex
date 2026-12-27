import { ChevronRight } from "lucide-react";
import type { Settings } from "../api/generated/types.gen";
import { ProviderLogo, providerKind } from "./provider-logo";
import { Button } from "./ui/button";

export type ProviderChoice =
  | { kind: "builtin"; id: string; name: string }
  | { kind: "custom"; name: string }
  | { kind: "oar"; runnerId: string; runnerName: string; runtime: string; name: string };

export function ApiChoices({
  settings,
  onChoose,
}: {
  settings: Settings;
  onChoose: (choice: ProviderChoice) => void;
}) {
  const choices: ProviderChoice[] = [];

  for (const id of ["openai", "anthropic", "deepseek", "openrouter"]) {
    const item = settings.builtins.find((b) => b.id === id);

    if (item && !settings.providers.some((p) => p.id === id))
      choices.push({ kind: "builtin", id, name: item.name });
  }

  choices.push({ kind: "custom", name: "Generic" });

  return (
    <div className="divide-y divide-border" role="group" aria-label="API provider">
      {choices.map((item) => (
        <Button
          key={item.name}
          aria-label={item.name}
          className="h-12 w-full justify-start gap-3 rounded-none px-1"
          variant="ghost"
          onClick={() => onChoose(item)}
        >
          <ProviderLogo kind={item.kind === "builtin" ? providerKind(item) : "http"} />
          {item.name}
          {item.kind === "custom" && (
            <span className="text-xs font-normal text-muted-foreground">Local or custom API</span>
          )}
          <ChevronRight className="ml-auto text-muted-foreground" aria-hidden />
        </Button>
      ))}
    </div>
  );
}
