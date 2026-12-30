import { useMutation, useQuery, type UseQueryResult } from "@tanstack/react-query";
import { getGlobalToolModelsOptions, getToolModelsOptions } from "../api/generated/@tanstack/react-query.gen";
import { setGlobalToolModel, setToolModel } from "../api/generated/sdk.gen";
import type { Error as ApiError, ToolModel } from "../api/generated/types.gen";
import { Failure, Loading } from "./feedback";
import { Select } from "./form";
import { Panel, Section, SettingRow } from "./page";

const slots = [
  ["decision", "Decision model"],
  ["image", "Image model"],
  ["transcription", "Transcription model"],
  ["synthesis", "Speech synthesis model"],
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
    mutationFn: async (body: { slot: string; provider: string; modelId: string; inherit?: boolean }) => {
      if (botId) await setToolModel({ path: { botId }, body, throwOnError: true });
      else await setGlobalToolModel({ body, throwOnError: true });
    },
    onSettled: async () => {
      await models.refetch();
    },
  });

  return (
    <Section
      title={botId ? "Tool models" : "Global tool models"}
      caption={
        botId
          ? "Use the global setting, choose a model for this Bot, or turn the tool off."
          : "Changes apply to all Bots that inherit this setting. Tool calls can incur charges."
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
                : !choices.length
                  ? "No compatible provider model"
                  : slot === "image" && current?.provider
                    ? current.operations.map((op) => (op === "image.edit" ? "Edit" : "Generate")).join(" · ")
                    : undefined;

            return (
              <SettingRow key={slot} first={index === 0} label={label} htmlFor={"tool-" + slot} hint={hint}>
                <Select
                  id={"tool-" + slot}
                  className="sm:w-[300px]"
                  value={selected}
                  disabled={save.isPending || !choices.length}
                  onChange={(event) => {
                    const choice = choices[Number(event.target.value)];

                    if (choice?.inherited) save.mutate({ slot, provider: "", modelId: "", inherit: true });
                    else
                      save.mutate({ slot, provider: choice?.provider ?? "", modelId: choice?.modelId ?? "" });
                  }}
                >
                  <option value={-1}>Off</option>
                  {choices.map((choice, i) => (
                    <option
                      key={choice.inherited ? "inherit" : choice.provider + "/" + choice.modelId}
                      value={i}
                      disabled={!choice.inherited && !choice.operations.length}
                    >
                      {choice.inherited ? "Global · " : ""}
                      {choice.provider ? choice.provider + " / " + choice.modelId : "Off"}
                    </option>
                  ))}
                </Select>
              </SettingRow>
            );
          })}
        </Panel>
      )}
      {save.isError && <Failure title="Could not save tool model" error={save.error} />}
    </Section>
  );
}
