import { useState } from "react";
import { ChevronRight } from "lucide-react";
import type { CatalogProvider, Settings } from "../api/generated/types.gen";
import { ProviderLogo, providerKind } from "./provider-logo";
import { Button } from "./ui/button";
import { Field, Input } from "./form";

export type ProviderChoice =
  | { kind: "custom"; name: string; directory?: CatalogProvider }
  | { kind: "oar"; runnerId: string; runnerName: string; runtime: string; name: string };

const pinned = ["openai", "anthropic", "deepseek", "openrouter", "groq", "xai"];

export function ApiChoices({
  settings,
  onChoose,
}: {
  settings: Settings;
  onChoose: (choice: ProviderChoice) => void;
}) {
  const [query, setQuery] = useState("");
  const terms = query.toLowerCase().trim().split(/\s+/).filter(Boolean);

  const items = (settings.directory ?? []).filter((item) =>
    terms.every((term) => `${item.id} ${item.name}`.toLowerCase().includes(term)),
  );

  const first = pinned.flatMap((id) => items.find((item) => item.id === id && item.api) ?? []);
  const ordered = [...first, ...items.filter((item) => !item.api || !pinned.includes(item.id))];

  return (
    <div className="flex min-w-0 flex-col gap-2">
      <Field label="Search providers">
        {({ id }) => <Input id={id} type="search" value={query} onChange={(e) => setQuery(e.target.value)} />}
      </Field>
      <div className="divide-y divide-border" role="group" aria-label="API providers">
        <Button
          className="h-12 w-full justify-start gap-3 rounded-none px-1"
          variant="ghost"
          aria-label="Generic"
          onClick={() => onChoose({ kind: "custom", name: "Generic" })}
        >
          <ProviderLogo kind="http" />
          Generic
          <span className="text-xs font-normal text-muted-foreground">Local or custom API</span>
          <ChevronRight className="ml-auto shrink-0 text-muted-foreground" aria-hidden />
        </Button>
        {ordered.length === 0 && (
          <p className="py-2 text-sm text-muted-foreground">No matching directory providers.</p>
        )}
        <div className="max-h-64 divide-y divide-border overflow-y-auto">
          {ordered.map((item) => (
            <Button
              key={item.id}
              aria-label={item.api ? item.name : `${item.name}, unsupported protocol`}
              className="h-12 w-full justify-start gap-3 rounded-none px-1"
              variant="ghost"
              disabled={!item.api}
              onClick={() => onChoose({ kind: "custom", name: item.name, directory: item })}
            >
              <ProviderLogo kind={providerKind(item)} className="shrink-0" />
              <span className="truncate">{item.name}</span>
              {item.api ? (
                <ChevronRight className="ml-auto shrink-0 text-muted-foreground" aria-hidden />
              ) : (
                <span className="ml-auto shrink-0 text-xs font-normal">Unsupported protocol</span>
              )}
            </Button>
          ))}
        </div>
      </div>
    </div>
  );
}
