import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { ArrowDown, ArrowUp, X } from "lucide-react";
import { setProviderGroupsMutation } from "../api/generated/@tanstack/react-query.gen";
import type { Provider, ProviderGroup } from "../api/generated/types.gen";
import { refreshSettings } from "../lib/queries";
import { useApp } from "../lib/app-state";
import { Failure } from "./feedback";
import { Field, Input, Select } from "./form";
import { InsetCard } from "./page";
import { Button } from "./ui/button";

const defaultThreshold = 95;

export function ProviderGroups({ providers, saved }: { providers: Provider[]; saved: ProviderGroup[] }) {
  const { notify } = useApp();

  const byRuntime = Map.groupBy(
    providers.filter((p) => p.api === "oar" && p.args),
    (p) => p.args!,
  );

  const runtimes = [...byRuntime].filter(
    ([runtime, accounts]) => accounts.length >= 2 || saved.some((group) => group.runtime === runtime),
  );

  const [drafts, setDrafts] = useState(saved);

  const save = useMutation({
    ...setProviderGroupsMutation(),
    onSuccess: async () => {
      await refreshSettings();
      notify("Provider groups saved.");
    },
  });

  if (!runtimes.length) return null;

  const groups = drafts.map((group) => ({
    ...group,
    members: group.members.filter((id) => byRuntime.get(group.runtime)?.some((p) => p.id === id)),
  }));

  const incomplete = groups.some((group) => group.members.length === 1);
  const changed = JSON.stringify(groups) !== JSON.stringify(saved);

  function update(group: ProviderGroup) {
    setDrafts((current) => [...current.filter((item) => item.runtime !== group.runtime), group]);
  }

  return (
    <InsetCard className="space-y-4 p-4">
      <div>
        <h2 className="font-medium">Provider groups</h2>
        <p className="text-sm text-muted-foreground">
          Select a member’s model to use this order on each new turn.
        </p>
      </div>
      <form
        className="space-y-4"
        onSubmit={(event) => {
          event.preventDefault();

          if (!incomplete) save.mutate({ body: groups.filter((group) => group.members.length >= 2) });
        }}
      >
        {runtimes.map(([runtime, accounts]) => {
          const group = groups.find((item) => item.runtime === runtime) ?? {
            runtime,
            members: [],
            threshold: defaultThreshold,
          };

          return (
            <ProviderGroupFields
              key={runtime}
              group={group}
              accounts={accounts}
              disabled={save.isPending}
              update={update}
            />
          );
        })}
        {save.error ? <Failure title="Could not save provider groups" error={save.error} /> : null}
        <Button type="submit" disabled={save.isPending || !changed || incomplete}>
          {save.isPending ? "Saving…" : "Save provider groups"}
        </Button>
      </form>
    </InsetCard>
  );
}

function ProviderGroupFields({
  group,
  accounts,
  disabled,
  update,
}: {
  group: ProviderGroup;
  accounts: Provider[];
  disabled: boolean;
  update: (group: ProviderGroup) => void;
}) {
  const { members } = group;
  const remaining = accounts.filter((p) => !members.includes(p.id));

  function move(from: number, to: number) {
    const next = [...members];
    const [member] = next.splice(from, 1);
    next.splice(to, 0, member);
    update({ ...group, members: next });
  }

  return (
    <fieldset disabled={disabled} className="space-y-3 border-t pt-3">
      <legend className="pr-2 font-medium">{group.runtime}</legend>
      {members.length > 0 ? (
        <ol className="divide-y rounded-md border">
          {members.map((id, index) => {
            const name = accounts.find((p) => p.id === id)?.name ?? id;

            return (
              <li key={id} className="flex items-center gap-1 px-2 py-1">
                <span className="min-w-0 flex-1 truncate text-sm">
                  {index + 1}. {name}
                </span>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  aria-label={`Move ${name} up`}
                  disabled={index === 0}
                  onClick={() => move(index, index - 1)}
                >
                  <ArrowUp aria-hidden />
                </Button>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  aria-label={`Move ${name} down`}
                  disabled={index === members.length - 1}
                  onClick={() => move(index, index + 1)}
                >
                  <ArrowDown aria-hidden />
                </Button>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  aria-label={`Remove ${name}`}
                  onClick={() => update({ ...group, members: members.filter((item) => item !== id) })}
                >
                  <X aria-hidden />
                </Button>
              </li>
            );
          })}
        </ol>
      ) : null}
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Add member" error={members.length === 1 ? "Add at least two providers." : undefined}>
          {({ id, describedBy, invalid }) => (
            <Select
              id={id}
              aria-describedby={describedBy}
              aria-invalid={invalid}
              value=""
              disabled={remaining.length === 0}
              onChange={(event) => update({ ...group, members: [...members, event.target.value] })}
            >
              <option value="" disabled>
                {remaining.length ? "Choose a provider" : "All providers added"}
              </option>
              {remaining.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Skip at quota used (%)">
          {({ id }) => (
            <Input
              id={id}
              type="number"
              min={1}
              max={100}
              required
              value={group.threshold ?? ""}
              onChange={(event) =>
                update({
                  ...group,
                  threshold: event.target.value === "" ? undefined : event.target.valueAsNumber,
                })
              }
            />
          )}
        </Field>
      </div>
    </fieldset>
  );
}
