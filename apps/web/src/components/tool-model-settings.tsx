import { ChevronDown } from "lucide-react";
import { useMutation, useQuery, type UseQueryResult } from "@tanstack/react-query";
import { getGlobalToolModelsOptions, getToolModelsOptions } from "../api/generated/@tanstack/react-query.gen";
import { setGlobalToolModel, setToolModel } from "../api/generated/sdk.gen";
import type { Error as ApiError, ToolModel, ToolModelSelection } from "../api/generated/types.gen";
import { Failure, Loading } from "./feedback";
import { Select } from "./form";
import { Panel, Section, SettingRow } from "./page";

const slots = [
  ["decision", "Decision"],
  ["image", "Image"],
  ["transcription", "Transcription"],
  ["synthesis", "Speech"],
] as const;

export function ToolModelSettings({ botId }: { botId: string }) {
  const models = useQuery(getToolModelsOptions({ path: { botId } }));

  return <ToolModelForm models={models} botId={botId} />;
}

export function GlobalToolModelSettings() {
  const models = useQuery(getGlobalToolModelsOptions());

  return <ToolModelForm models={models} />;
}

function ToolModelForm({ models, botId }: { models: UseQueryResult<ToolModel[], ApiError>; botId?: string }) {
  const save = useMutation({
    mutationFn: async (body: ToolModelSelection) => {
      if (botId !== undefined) await setToolModel({ path: { botId }, body, throwOnError: true });
      else await setGlobalToolModel({ body, throwOnError: true });
    },
    onSettled: async () => {
      await models.refetch();
    },
  });

  return (
    <Section
      title={botId !== undefined ? "Tool models" : "Global tool models"}
      caption={
        botId !== undefined
          ? "Follow Global, choose a model or turn a tool off for this Bot. Calls can incur charges."
          : "New Bots and Bots that follow Global use these models. Calls can incur charges."
      }
    >
      {models.isPending ? (
        <Loading />
      ) : models.isError ? (
        <Failure
          title="Could not load tool models"
          error={models.error}
          retry={() => void models.refetch()}
        />
      ) : (
        <Panel>
          {slots.map(([slot, label], index) => {
            const choices = models.data.filter((m) => m.slot === slot);
            const selected = choices.findIndex((m) => m.selected);
            const current = choices[selected];

            const hint =
              current?.provider && !current.operations.length
                ? "Unavailable"
                : !choices.some((m) => m.operations.length)
                  ? "Add a compatible provider"
                  : slot === "image" && current?.provider
                    ? current.operations.map((op) => (op === "image.edit" ? "Edit" : "Generate")).join(" · ")
                    : undefined;

            return (
              <SettingRow
                inline
                hintId={"hint-" + slot}
                key={slot}
                first={index === 0}
                label={label}
                htmlFor={"tool-" + slot}
                hint={hint}
              >
                <div className="relative flex min-h-11 min-w-0 w-full items-center gap-2 rounded-dex-field text-right focus-within:ring-2 focus-within:ring-ring sm:w-[220px]">
                  <div aria-hidden="true" className="min-w-0 flex-1">
                    <span className="block truncate text-sm font-medium">{current?.modelId || "Off"}</span>
                    <span className="block truncate text-dex-detail text-muted-foreground">
                      {current?.inherited ? "Global" : botId !== undefined ? "This Bot" : ""}
                      {current?.provider && (botId !== undefined ? " · " : "") + current.provider}
                    </span>
                  </div>
                  <ChevronDown aria-hidden="true" size={16} className="shrink-0 text-muted-foreground" />
                  <Select
                    id={"tool-" + slot}
                    aria-describedby={hint ? "hint-" + slot : undefined}
                    title={current?.provider ? current.provider + " / " + current.modelId : undefined}
                    className="absolute inset-0 h-full min-h-9 cursor-pointer opacity-0 disabled:opacity-0"
                    value={selected}
                    disabled={save.isPending || !choices.length}
                    onChange={(event) => {
                      const choice = choices[Number(event.target.value)];

                      if (choice?.inherited) save.mutate({ slot, provider: "", modelId: "", inherit: true });
                      else
                        save.mutate({
                          slot,
                          provider: choice?.provider ?? "",
                          modelId: choice?.modelId ?? "",
                        });
                    }}
                  >
                    <option value={-1}>Off</option>
                    {choices.map((choice, i) => (
                      <option
                        key={choice.inherited ? "inherit" : choice.provider + "/" + choice.modelId}
                        value={i}
                        disabled={!choice.inherited && !choice.operations.length}
                      >
                        {choice.inherited ? "Global · " : botId !== undefined ? "Bot · " : ""}
                        {choice.provider ? choice.provider + " / " + choice.modelId : "Off"}
                      </option>
                    ))}
                  </Select>
                </div>
              </SettingRow>
            );
          })}
        </Panel>
      )}
      {save.isError && <Failure title="Could not save tool model" error={save.error} />}
    </Section>
  );
}
