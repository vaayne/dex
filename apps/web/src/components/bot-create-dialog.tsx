import { useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  createBotMutation,
  getBotOptions,
  listBotsQueryKey,
  listModelsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { findModel, thinkingNames } from "../lib/bot";
import { queryClient } from "../lib/queries";
import { AdaptiveOverlay } from "./dialog";
import { Field, Input } from "./form";
import { Button } from "./ui/button";
import { Failure, Loading } from "./feedback";
import { ModelPicker } from "./model-picker";
import type { Bot, Model } from "../api/generated/types.gen";

export function BotCreateDialog({ onClose }: { onClose: () => void }) {
  // The loading placeholder and form use different overlays.
  const [opener] = useState(() =>
    document.activeElement instanceof HTMLElement ? document.activeElement : null,
  );

  const finalFocus = () => (opener?.isConnected ? opener : true);

  // A new bot starts with a copy of the default bot's model, fallback, and workdir.
  const template = useQuery(getBotOptions({ path: { botId: "default" } }));
  const models = useQuery(listModelsOptions());

  return template.data ? (
    <CreateForm
      defaults={template.data}
      models={models.data?.models}
      onClose={onClose}
      finalFocus={finalFocus}
    />
  ) : (
    <AdaptiveOverlay
      title="Create bot"
      onClose={onClose}
      finalFocus={finalFocus}
      footer={<Button onClick={onClose}>Cancel</Button>}
    >
      {template.error ? <Failure error={template.error} /> : <Loading rows={2} />}
    </AdaptiveOverlay>
  );
}

function CreateForm({
  defaults,
  models,
  onClose,
  finalFocus,
}: {
  defaults: Bot;
  models: Model[] | undefined;
  onClose: () => void;
  finalFocus: () => HTMLElement | true;
}) {
  const [name, setName] = useState("");

  const [model, setModel] = useState({
    provider: defaults.provider,
    modelId: defaults.modelId,
    thinkingLevel: defaults.thinkingLevel,
  });

  const [modelName, setModelName] = useState<string | null>(null);

  const [fallback, setFallback] = useState({
    provider: defaults.fallbackProvider,
    modelId: defaults.fallbackModelId,
  });

  const [fallbackName, setFallbackName] = useState<string | null>(null);

  const navigate = useNavigate();

  const create = useMutation({
    ...createBotMutation(),
    onSuccess: async (bot) => {
      await queryClient.invalidateQueries({ queryKey: listBotsQueryKey() });
      onClose();
      await navigate({ to: "/b/$botId", params: { botId: bot.id! } });
    },
  });

  const trimmed = name.trim();

  const primaryLabel =
    modelName ?? (model.modelId ? findModel(model.provider, model.modelId, models).label : "Choose model");

  const fallbackLabel =
    fallbackName ??
    (fallback.modelId ? findModel(fallback.provider, fallback.modelId, models).label : "None");

  return (
    <AdaptiveOverlay
      title="Create bot"
      pending={create.isPending}
      onClose={onClose}
      finalFocus={finalFocus}
      footer={
        <>
          <Button variant="secondary" disabled={create.isPending} onClick={onClose}>
            Cancel
          </Button>
          <Button
            type="submit"

            form="create-bot"
            disabled={!trimmed || Array.from(trimmed).length > 40 || create.isPending}
          >
            {create.isPending ? "Creating…" : "Create bot"}
          </Button>
        </>
      }
    >
      <form
        id="create-bot"
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();

          if (trimmed && Array.from(trimmed).length <= 40 && !create.isPending)
            create.mutate({
              body: {
                name: trimmed,
                provider: model.provider,
                modelId: model.modelId,
                thinkingLevel: model.thinkingLevel,
                fallbackProvider: fallback.provider,
                fallbackModelId: fallback.modelId,
              },
            });
        }}
      >
        <Field label="Name">
          {({ id }) => (
            <Input
              id={id}
              autoFocus
              required
              value={name}
              onChange={(event) => setName(event.target.value)}
            />
          )}
        </Field>
        <Field label="Model">
          {({ id }) => (
            <ModelPicker
              side="top"
              override={{
                value: model.modelId ? model : null,
                defaultName: "None",
                clearLabel: "No primary model",
                thinkingLevel: model.thinkingLevel,
                save: async (selected, thinkingLevel) => {
                  if (selected) {
                    setModel({ provider: selected.provider, modelId: selected.id, thinkingLevel });
                    setModelName(selected.name);
                  } else {
                    setModel({ provider: "", modelId: "", thinkingLevel: "" });
                    setModelName(null);
                  }
                },
              }}
              trigger={
                <Button id={id} variant="secondary" className="w-fit max-w-full self-start truncate">
                  {primaryLabel}
                  {model.thinkingLevel ? ` · ${thinkingNames[model.thinkingLevel]}` : ""}
                </Button>
              }
            />
          )}
        </Field>
        <Field label="Fallback model">
          {({ id }) => (
            <ModelPicker
              side="top"
              override={{
                value: fallback.modelId ? fallback : null,
                defaultName: "None",
                clearLabel: "No fallback model",
                save: async (selected: Model | null) => {
                  if (selected) {
                    setFallback({ provider: selected.provider, modelId: selected.id });
                    setFallbackName(selected.name);
                  } else {
                    setFallback({ provider: "", modelId: "" });
                    setFallbackName(null);
                  }
                },
              }}
              trigger={
                <Button id={id} variant="secondary" className="w-fit max-w-full self-start truncate">
                  {fallbackLabel}
                </Button>
              }
            />
          )}
        </Field>
        {create.isError ? <Failure title="Could not create bot" error={create.error} /> : null}
      </form>
    </AdaptiveOverlay>
  );
}
