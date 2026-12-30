import { useMutation, useQuery } from "@tanstack/react-query";
import { getToolModelsOptions } from "../api/generated/@tanstack/react-query.gen";
import { setToolModel } from "../api/generated/sdk.gen";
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
  const path = { botId };
  const models = useQuery(getToolModelsOptions({ path }));

  const save = useMutation({
    mutationFn: async (body: { slot: string; provider: string; modelId: string }) => {
      await setToolModel({ path, body, throwOnError: true });
    },
    onSettled: async () => {
      await models.refetch();
    },
  });

  return (
    <Section
      title="Tool models"
      caption="Each choice enables one tool for this Bot only. Choose None to disable it."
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
              current && !current.operations.length
                ? "Unavailable"
                : !choices.length
                  ? "No compatible provider model"
                  : slot === "image" && current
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
                    save.mutate({ slot, provider: choice?.provider ?? "", modelId: choice?.modelId ?? "" });
                  }}
                >
                  <option value={-1}>None</option>
                  {choices.map((choice, i) => (
                    <option
                      key={choice.provider + "/" + choice.modelId}
                      value={i}
                      disabled={!choice.operations.length}
                    >
                      {choice.provider} / {choice.modelId}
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
