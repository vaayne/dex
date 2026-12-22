import { useId, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Box, ChevronRight, Laptop, Monitor, Plus, SquareTerminal } from "lucide-react";
import type { Bot, Runner, RunnerKind, RunnerTestResult } from "../api/generated/types.gen";
import {
  deleteRunnerMutation,
  discoverSshConfigOptions,
  getHealthOptions,
  getSettingsOptions,
  listBotsOptions,
  listRunnersOptions,
  testRunnerMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { useApp } from "../lib/app-state";
import { reassignedBot, saveBot } from "../lib/bot";
import { runnerAttention, runnerKindBadge, runnerOptionLabel, formatSshTarget } from "../lib/runners";
import { refreshRunners } from "../lib/queries";
import { BotAvatarStack } from "./bot-avatar";
import { Confirm } from "./confirm";
import { SettingsDrawer } from "./dialog";
import { Failure, Loading } from "./feedback";
import { Field, Select } from "./form";
import { Panel } from "./page";
import { RunnerDesktop } from "./runner-desktop";
import { RunnerDialog, runnerChoices } from "./runner-dialog";
import { SettingsPage } from "./settings-switcher";
import { Button } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";

type Selection = { kind: RunnerKind | null } | { id: string; action?: "desktop" | "install" };

export function Runners({ desktopRunnerId }: { desktopRunnerId?: string }) {
  const quickId = useId();

  const query = useQuery({
    ...listRunnersOptions(),
    refetchInterval: ({ state }) => (state.data?.runners.some((env) => env.kind === "runner") ? 5000 : false),
  });

  const healthQuery = useQuery(getHealthOptions());
  const botsQuery = useQuery(listBotsOptions());
  const sshConfigQuery = useQuery(discoverSshConfigOptions());

  const [selection, select] = useState<Selection | null>(
    desktopRunnerId ? { id: desktopRunnerId, action: "desktop" } : null,
  );

  const [removeOpen, setRemoveOpen] = useState(false);
  const [probes, setProbes] = useState<Record<string, RunnerTestResult>>({});
  const serverVersion = healthQuery.data?.version;
  const envs = query.data?.runners ?? [];
  const sshHosts = sshConfigQuery.data?.hosts ?? [];

  const importHosts = sshHosts.filter(
    (host) => !envs.some((env) => env.kind === "ssh" && env.config.host === host.alias),
  );

  const usersByEnv = new Map<string, Bot[]>();

  for (const bot of botsQuery.data?.bots ?? []) {
    const id = bot.workdir.runnerId || "local";
    const users = usersByEnv.get(id) ?? [];
    users.push(bot);
    usersByEnv.set(id, users);
  }

  const test = useMutation({
    ...testRunnerMutation(),
    onSuccess: (result, { path }) => {
      setProbes((current) => ({ ...current, [path.runnerId]: result }));
    },
  });

  const selectedId = selection && "id" in selection ? selection.id : undefined;
  const selected = envs.find((env) => env.id === selectedId);
  const action = selection && "id" in selection ? selection.action : undefined;
  const pendingTest = test.isPending ? test.variables.path.runnerId : undefined;
  const error = test.isError && test.variables?.path.runnerId === selectedId ? test.error : null;
  const attentionCount = envs.filter((env) => runnerAttention(env, serverVersion, probes[env.id])).length;

  function close() {
    select(null);
  }

  function runTest(id: string) {
    test.mutate({ path: { runnerId: id } });
  }

  return (
    <SettingsPage
      page="/settings/runners"
      title="Runners"
      description={
        query.isSuccess ? `${envs.length + 1} available · ${attentionCount} need attention` : undefined
      }
      actions={
        <Button
          size="sm"
          className="max-sm:min-h-11 pointer-coarse:min-h-11"
          onClick={() => select({ kind: null })}
        >
          <Plus data-icon="inline-start" /> Add Runner
        </Button>
      }
    >
      {query.isPending ? (
        <Loading />
      ) : query.isError && !query.data ? (
        <Failure title="Could not load Runners" error={query.error} retry={() => void query.refetch()} />
      ) : (
        <>
          <Panel className="divide-y divide-border">
            <div className="flex min-h-13 flex-wrap items-center gap-x-3 px-3 py-1.5">
              <span className="flex size-9 shrink-0 items-center justify-center rounded-lg border border-border">
                <Monitor className="size-4" aria-hidden />
              </span>
              <div className="min-w-0 flex-1">
                <h3 className="text-sm font-medium">Local</h3>
                <p className="text-xs text-muted-foreground">Built-in · This device</p>
              </div>
              <BotAvatarStack bots={usersByEnv.get("local") ?? []} />
              <Button
                size="sm"
                variant="outline"
                className="max-sm:min-h-11 pointer-coarse:min-h-11"
                onClick={() => select({ id: "local", action: "desktop" })}
              >
                Desktop
              </Button>
            </div>

            {envs.map((env) => {
              const probe = probes[env.id];
              const attention = runnerAttention(env, serverVersion, probe);
              const Icon = runnerChoices[env.kind].icon;

              const platform =
                env.kind === "runner"
                  ? [env.runner?.os, env.runner?.arch].filter(Boolean).join("/")
                  : [probe?.platform, probe?.arch].filter(Boolean).join("/");

              const metadata = [
                runnerKindBadge(env),
                env.kind === "ssh" ? formatSshTarget(env.config) : null,
                platform,
              ]
                .filter(Boolean)
                .join(" · ");

              return (
                <div key={env.id} className="flex flex-col gap-1 px-3 py-1.5">
                  <div className="flex min-h-11 items-center gap-2">
                    <Button
                      variant="ghost"
                      aria-label={`Edit ${env.name}`}
                      className="h-auto min-h-11 min-w-0 flex-1 justify-start gap-3 rounded-lg px-0 text-left"
                      onClick={() => select({ id: env.id })}
                    >
                      <span className="relative flex size-9 shrink-0 items-center justify-center rounded-lg border border-border">
                        <Icon className="size-4" aria-hidden />
                        {env.runner?.online ? (
                          <span
                            role="img"
                            aria-label="Online"
                            title="Online"
                            className="absolute right-0 bottom-0 size-2 rounded-full bg-green-solid motion-safe:animate-pulse"
                          />
                        ) : null}
                      </span>
                      <span className="min-w-0 flex-1">
                        <span className="block truncate">{env.name}</span>
                        <span
                          className="block truncate text-xs font-normal text-muted-foreground"
                          title={metadata}
                        >
                          {metadata}
                        </span>
                      </span>
                      <ChevronRight className="size-4 text-muted-foreground" aria-hidden />
                    </Button>
                    <BotAvatarStack bots={usersByEnv.get(env.id) ?? []} />
                    {env.kind === "runner" ? (
                      <Button
                        size="sm"
                        variant="outline"
                        className="max-sm:min-h-11 pointer-coarse:min-h-11"
                        onClick={() => select({ id: env.id, action: attention ? "install" : "desktop" })}
                      >
                        {attention ? "Install cmd" : "Desktop"}
                      </Button>
                    ) : (
                      <Button
                        size="sm"
                        variant="outline"
                        className="max-sm:min-h-11 pointer-coarse:min-h-11"
                        aria-label={`Test ${env.name}`}
                        disabled={pendingTest === env.id}
                        onClick={() => {
                          select({ id: env.id });
                          runTest(env.id);
                        }}
                      >
                        Test
                      </Button>
                    )}
                  </div>
                  {attention ? (
                    <div
                      className={
                        attention.tone === "negative"
                          ? "rounded-md bg-red-tint px-2 py-0.5"
                          : "rounded-md bg-orange-tint px-2 py-0.5"
                      }
                    >
                      <StatusBadge
                        size="sm"
                        status="needs_attention"
                        label={attention.label}
                        tone={attention.tone}
                        className="h-auto whitespace-normal"
                      />
                    </div>
                  ) : null}
                </div>
              );
            })}
          </Panel>

          {selectedId && selectedId !== "local" && !selected ? (
            <p className="mt-3 text-sm text-muted-foreground">No Runner with that ID.</p>
          ) : null}

          <section aria-labelledby={quickId} className="mt-6 space-y-2 border-t border-border pt-3">
            <h2 id={quickId} className="text-xs font-medium text-muted-foreground">
              Quick Connect
            </h2>
            <div className="flex flex-wrap gap-2">
              <Button
                size="sm"
                variant="outline"
                className="max-sm:min-h-11 pointer-coarse:min-h-11"
                onClick={() => select({ kind: "runner" })}
              >
                <Laptop data-icon="inline-start" /> Machine
              </Button>
              {sshHosts.length > 0 ? (
                <Button
                  size="sm"
                  variant="outline"
                  className="max-sm:min-h-11 pointer-coarse:min-h-11"
                  onClick={() => select({ kind: "ssh" })}
                >
                  <SquareTerminal data-icon="inline-start" /> ~/.ssh/config
                </Button>
              ) : null}
              <Button
                size="sm"
                variant="outline"
                className="max-sm:min-h-11 pointer-coarse:min-h-11"
                onClick={() => select({ kind: "e2b" })}
              >
                <Box data-icon="inline-start" /> Sandbox
              </Button>
            </div>
          </section>
        </>
      )}

      {selectedId === "local" ? (
        <SettingsDrawer title="Local desktop" onClose={close} footer={null}>
          <RunnerDesktop runnerId="local" runnerName="Local" online autoOpen />
        </SettingsDrawer>
      ) : selected || (selection && "kind" in selection) ? (
        <RunnerDialog
          key={selected?.id ?? "new"}
          existing={selected}
          initialKind={selection && "kind" in selection ? selection.kind : null}
          initialAction={action}
          runners={envs}
          serverVersion={serverVersion}
          users={selected ? (usersByEnv.get(selected.id) ?? []) : []}
          sshHosts={sshHosts}
          importHosts={importHosts}
          identityFiles={sshConfigQuery.data?.identityFiles ?? []}
          savedTest={selected ? probes[selected.id] : undefined}
          testing={selected && pendingTest === selected.id}
          testError={error}
          onTest={runTest}
          onClearTest={(id) =>
            setProbes((current) => {
              const next = { ...current };
              delete next[id];

              return next;
            })
          }
          onRemove={() => setRemoveOpen(true)}
          onClose={close}
        />
      ) : null}

      {selected && removeOpen ? (
        <DeleteRunnerDialog
          env={selected}
          users={usersByEnv.get(selected.id) ?? []}
          others={envs.filter((env) => env.id !== selected.id)}
          onCancel={() => setRemoveOpen(false)}
          onRemoved={() => {
            setRemoveOpen(false);
            close();
          }}
        />
      ) : null}
    </SettingsPage>
  );
}

function DeleteRunnerDialog({
  env,
  users,
  others,
  onCancel,
  onRemoved,
}: {
  env: Runner;
  users: Bot[];
  others: Runner[];
  onCancel: () => void;
  onRemoved: () => void;
}) {
  const { notify } = useApp();
  const [targetEnvId, setTargetEnvId] = useState("");
  const current = users.length > 0;
  const names = users.map((bot) => bot.name).join(", ");
  const machine = env.kind === "runner";
  const settings = useQuery({ ...getSettingsOptions(), enabled: machine, staleTime: 0 });

  const hasProviders = settings.data?.providers.some((p) => p.api === "oar" && p.runnerId === env.id);

  const canRemove = !machine || (settings.isSuccess && !settings.isFetching && !hasProviders);

  const remove = useMutation({
    ...deleteRunnerMutation(),
    onSettled: () => refreshRunners(),
  });

  const reassign = useMutation({
    mutationFn: async () => {
      await Promise.all(
        users.map((user) => saveBot(user.id!, (bot) => reassignedBot(bot, env.id, targetEnvId))),
      );
    },
  });

  const pending = reassign.isPending || remove.isPending;

  async function confirm() {
    if (!canRemove) return;

    if (current && !reassign.isSuccess) await reassign.mutateAsync();
    await remove.mutateAsync({ path: { runnerId: env.id } });
    onRemoved();
    notify(`Removed ${env.name}.`);
  }

  return (
    <Confirm
      title={`Remove ${env.name}?`}
      description={
        hasProviders
          ? "Remove the CLI providers that use this Machine first."
          : settings.isFetching && machine
            ? "Checking which providers use this Runner."
            : "Dex deletes this Runner configuration."
      }
      confirmLabel={current ? "Reassign bots and remove" : "Remove Runner"}
      pending={pending}
      disabled={!canRemove}
      error={reassign.error ?? remove.error ?? (machine ? settings.error : null)}
      onCancel={onCancel}
      onConfirm={() => void confirm().catch(() => {})}
    >
      {current && canRemove ? (
        <div className="flex flex-col gap-3 rounded-md bg-orange-tint p-3">
          <p className="text-sm font-medium text-foreground">
            {names} {users.length === 1 ? "uses" : "use"} this Runner now.
          </p>
          <Field
            label={users.length === 1 ? "Before removal, move the bot to" : "Before removal, move bots to"}
            hint="Each moved Bot keeps its model and uses the Bot workspace of that Runner."
          >
            {({ id }) => (
              <Select
                id={id}
                value={targetEnvId}
                disabled={pending}
                onChange={(event) => setTargetEnvId(event.target.value)}
              >
                <option value="">Local</option>
                {others.map((item) => (
                  <option key={item.id} value={item.id}>
                    {runnerOptionLabel(item)}
                  </option>
                ))}
              </Select>
            )}
          </Field>
        </div>
      ) : null}
    </Confirm>
  );
}
