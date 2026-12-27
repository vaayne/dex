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
  selected,
}: {
  settings: Settings;
  onChoose: (choice: ProviderChoice) => void;
  selected?: string;
}) {
  const choices: ProviderChoice[] = [];

  for (const id of ["openai", "anthropic", "deepseek", "openrouter"]) {
    const item = settings.builtins.find((b) => b.id === id);

    if (item && !settings.providers.some((p) => p.id === id))
      choices.push({ kind: "builtin", id, name: item.name });
  }

  choices.push({ kind: "custom", name: "Generic" });

  return (
    <div className="flex flex-wrap gap-2" role="group" aria-label="API provider">
      {choices.map((item) => (
        <Button
          key={item.name}
          size="sm"
          variant={selected === item.name ? "secondary" : "outline"}
          aria-pressed={selected === item.name}
          onClick={() => {
            if (selected !== item.name) onChoose(item);
          }}
        >
          <ProviderLogo kind={item.kind === "builtin" ? providerKind(item) : "http"} />
          {item.name}
        </Button>
      ))}
    </div>
  );
}
