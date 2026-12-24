import { ScopePicker, toolScope } from "./plugin-scope";
import { useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { listBotsOptions } from "../../api/generated/@tanstack/react-query.gen";
import { createBotSession, sendMessage, installPlugin } from "../../api/generated/sdk.gen";
import type { InstalledPlugin } from "../../api/generated/types.gen";
import { pluginRequest } from "../../lib/plugin-request";
import { refreshSessions } from "../../lib/queries";
import { newId } from "../../lib/utils";
import { AdaptiveOverlay } from "../dialog";
import { Failure } from "../feedback";
import { Field, Select, Textarea } from "../form";
import { Button, buttonVariants } from "../ui/button";
import { UploadButtons, useRefreshPlugins } from "./plugins-workbench";
import { readPluginUpload } from "./plugin-source";

export function ManagePlugin({ target }: { target?: string }) {
  return (
    <Link
      className={buttonVariants({ size: "sm", variant: "outline" })}
      to="/integrations"
      search={{ section: "plugins", target }}
    >
      Manage Plugin
    </Link>
  );
}

export function CapabilityActions({
  kind,
  search,
  target,
  adding,
  close,
  empty,
  children,
  onMcp,
  onInstalled,
}: {
  kind: "Tool" | "Event";
  search: string;
  target?: string;
  adding: boolean;
  close: () => void;
  empty: boolean;
  children?: ReactNode;
  onMcp?: () => void;
  onInstalled: (plugin: InstalledPlugin) => void;
}) {
  const [step, setStep] = useState<"agent" | "install">();
  const refresh = useRefreshPlugins();
  const [scope, setScope] = useState("");

  const install = useMutation({
    mutationFn: async (files: File[]) =>
      (
        await installPlugin({
          body: {
            ...(await readPluginUpload(files)),
            toolScope: kind === "Tool" ? toolScope(scope) : undefined,
          },
          throwOnError: true,
        })
      ).data,
    onSuccess: async (plugin) => {
      await refresh();

      if (kind === "Tool" ? plugin.manifest.tools : plugin.manifest.events && plugin.enabled) {
        onInstalled(plugin);
        dismiss();
      }
    },
    onError: refresh,
  });

  function dismiss() {
    setStep(undefined);
    close();
    install.reset();
  }

  const actions = (
    <div className="flex flex-wrap gap-2">
      <Button size="sm" className="max-sm:min-h-11" variant="outline" onClick={() => setStep("agent")}>
        Create with Agent
      </Button>
      {onMcp ? (
        <Button size="sm" className="max-sm:min-h-11" variant="outline" onClick={onMcp}>
          Connect MCP Server
        </Button>
      ) : null}
      <Button size="sm" className="max-sm:min-h-11" variant="outline" onClick={() => setStep("install")}>
        Install Plugin
      </Button>
    </div>
  );

  return (
    <>
      {!adding && !step && empty && search.trim() ? (
        <div className="space-y-2">
          <p className="break-words text-sm text-muted-foreground">
            {kind === "Tool" ? "No configured tools match" : "No events match"} “{search.trim()}”.
          </p>
          {actions}
        </div>
      ) : null}
      {step === "agent" ? (
        <AgentRequest kind={kind} initial={search.trim()} target={target} close={dismiss} />
      ) : step === "install" ? (
        <AdaptiveOverlay
          title="Install Plugin"
          pending={install.isPending}
          onClose={dismiss}
          footer={
            <Button variant="secondary" disabled={install.isPending} onClick={dismiss}>
              Done
            </Button>
          }
        >
          <div className="space-y-3">
            <p className="text-sm">
              Choose a trusted file or directory. Uploading installs the plugin or updates the shared copy for
              all Bots.
            </p>
            {kind === "Tool" ? (
              <ScopePicker value={scope} change={setScope} pending={install.isPending} />
            ) : (
              <p className="text-sm">New plugins grant no tool access here.</p>
            )}
            <UploadButtons pending={install.isPending} upload={(files) => install.mutate(files)} />
            {install.isPending ? <p role="status">Installing…</p> : null}
            {install.isError ? <Failure title="Could not install plugin" error={install.error} /> : null}
            {install.data ? (
              <div role="status" className="space-y-2 text-sm">
                <p>
                  Installed {install.data.manifest.name}.{" "}
                  {kind === "Event" && install.data.manifest.events
                    ? "This plugin is disabled. Enable it in Manage Plugin."
                    : `This plugin has no ${kind} capability.`}
                </p>
                {kind === "Event" && install.data.manifest.events ? (
                  <ManagePlugin target={target} />
                ) : (
                  <Link
                    onClick={dismiss}
                    className="underline"
                    to="/integrations"
                    search={{ section: kind === "Tool" ? "events" : "tools", target }}
                  >
                    {kind === "Tool" ? "Open Events" : "Open Tools"}
                  </Link>
                )}
              </div>
            ) : null}
          </div>
        </AdaptiveOverlay>
      ) : adding ? (
        <AdaptiveOverlay
          title={"Add " + kind}
          onClose={dismiss}
          footer={
            <Button variant="secondary" onClick={dismiss}>
              Cancel
            </Button>
          }
        >
          <div className="space-y-4">
            {children}
            {actions}
          </div>
        </AdaptiveOverlay>
      ) : null}
    </>
  );
}

function AgentRequest({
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
        const { data } = await createBotSession({ path: { botId }, throwOnError: true });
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
            disabled={!available?.modelId || !request.trim() || start.isPending}
            onClick={() => start.mutate()}
          >
            {attempt ? "Retry" : "Start Session"}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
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
