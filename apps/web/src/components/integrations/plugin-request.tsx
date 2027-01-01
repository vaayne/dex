import { useCreationProject } from "../creation-fields";
import { openSession } from "../../lib/creation";
import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { listBotsOptions } from "../../api/generated/@tanstack/react-query.gen";
import { sendMessage } from "../../api/generated/sdk.gen";
import { pluginRequest } from "../../lib/plugin-request";
import { refreshSessions } from "../../lib/queries";
import { newId } from "../../lib/utils";
import { AdaptiveOverlay } from "../dialog";
import { Failure } from "../feedback";
import { Field, Select, Textarea } from "../form";
import { Button } from "../ui/button";

export function AgentRequest({
  kind,
  initial,
  target,
  close,
}: {
  kind: "Tool" | "Event";
  initial: string;
  target?: string;
  close: () => void;
}) {
  const bots = useQuery(listBotsOptions());
  const navigate = useNavigate();
  const project = useCreationProject();
  const [request, setRequest] = useState(initial);
  const [picked, setPicked] = useState(target);
  const botId = picked ?? bots.data?.bots.find((bot) => bot.id === "default")?.id ?? bots.data?.bots[0]?.id;
  const available = bots.data?.bots.find((bot) => bot.id === botId);
  const [attempt, setAttempt] = useState<{ botId: string; sessionId: number; id: string; text: string }>();

  const start = useMutation({
    mutationFn: async () => {
      if (!botId || !available) throw new Error("Choose an available Bot.");
      let input = attempt;

      if (!input) {
        const { data } = await openSession({ botId, projectId: project.projectId });

        input = { botId, sessionId: data.id, id: newId(), text: pluginRequest(kind, request.trim(), botId) };
        setAttempt(input);
      }

      const { sessionId, id, text } = input;
      await sendMessage({ path: { botId: input.botId, sessionId }, body: { id, text }, throwOnError: true });
      await refreshSessions(input.botId);

      return input;
    },
    onSuccess: (input) =>
      void navigate({
        to: "/b/$botId/s/$sessionId",
        params: { botId: input.botId, sessionId: String(input.sessionId) },
      }),
  });

  const locked = !!attempt || start.isPending;

  return (
    <AdaptiveOverlay
      title="Create with Agent"
      description={
        "Describe the " +
        kind.toLowerCase() +
        ". Keep secrets out of chat. Review permissions before you approve installation."
      }
      pending={start.isPending}
      onClose={close}
      footer={
        <>
          <Button disabled={start.isPending} variant="secondary" onClick={close}>
            Cancel
          </Button>
          <Button
            disabled={
              (!project.ready && !attempt) || !available?.modelId || !request.trim() || start.isPending
            }
            onClick={() => start.mutate()}
          >
            {attempt ? "Retry" : "Start Session"}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {project.select(locked)}
        <Field label="Request">
          {({ id }) => (
            <Textarea
              id={id}
              value={request}
              maxLength={2000}
              disabled={locked}
              onChange={(event) => setRequest(event.target.value)}
            />
          )}
        </Field>
        <Field label="Bot">
          {({ id }) => (
            <Select
              id={id}
              value={available ? botId : ""}
              disabled={locked}
              onChange={(event) => setPicked(event.target.value)}
            >
              {!available ? (
                <option value="" disabled>
                  Select a Bot
                </option>
              ) : null}
              {bots.data?.bots.map((bot) => (
                <option key={bot.id} value={bot.id}>
                  {bot.name}
                </option>
              ))}
            </Select>
          )}
        </Field>
        {available && !available.modelId ? (
          <p className="text-sm text-muted-foreground">
            Choose a Bot with a model or set a model in Bot settings.
          </p>
        ) : null}
        {bots.isError ? (
          <Failure title="Could not load Bots" error={bots.error} retry={() => void bots.refetch()} />
        ) : null}
        {start.isError ? <Failure title="Could not start Session" error={start.error} /> : null}
      </div>
    </AdaptiveOverlay>
  );
}
