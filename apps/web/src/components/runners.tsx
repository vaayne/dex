import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ChevronRight, Plus, Terminal } from "lucide-react";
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
import { sampleInterval } from "../lib/runner-resources";
import { useForeground } from "../lib/use-foreground";
import { useApp } from "../lib/app-state";
import { reassignedBot, saveBot } from "../lib/bot";
import { runnerAttention, runnerKindBadge, runnerOptionLabel, formatSshTarget } from "../lib/runners";
import { MachineList, type MachineFilter } from "./runner-resources";
import { refreshRunners } from "../lib/queries";
import { BotAvatarStack } from "./bot-avatar";
import { Confirm } from "./confirm";
import { SettingsDrawer } from "./dialog";
import { Failure, Loading } from "./feedback";
import { Field, Select } from "./form";
import { Panel } from "./page";
import { RunnerDesktop } from "./runner-desktop";
import { RunnerPreviews } from "./runner-previews";
import { RunnerDialog, runnerChoices } from "./runner-dialog";
import { ActiveDockerInstances, useDockerRunners } from "./runners-docker";
import { SettingsPage } from "./settings-switcher";
import { Button } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";

type Selection = { kind: RunnerKind | null } | { id: string; action?: "desktop" | "install" };

export function Runners({ desktopRunnerId }: { desktopRunnerId?: string }) {
  const foreground = useForeground();

  const query = useQuery({
    ...listRunnersOptions(),
    enabled: foreground,
    staleTime: 0,
    refetchOnWindowFocus: false,
    refetchInterval: ({ state }) =>
      state.data?.runners.some((env) => env.kind === "runner") ? sampleInterval : false,
  });

  const docker = useDockerRunners(foreground);
  const healthQuery = useQuery(getHealthOptions());
  const botsQuery = useQuery(listBotsOptions());
  const sshConfigQuery = useQuery(discoverSshConfigOptions());

  const [selection, select] = useState<Selection | null>(
    desktopRunnerId ? { id: desktopRunnerId, action: "desktop" } : null,
  );

  const [filter, setFilter] = useState<MachineFilter>("all");
  const [removeOpen, setRemoveOpen] = useState(false);
  const [probes, setProbes] = useState<Record<string, RunnerTestResult>>({});
  const serverVersion = healthQuery.data?.version;
  const envs = query.data?.runners ?? [];
  const dockerHosts = docker.hosts.data?.hosts ?? [];
  const dockerHostById = new Map(dockerHosts.map((host) => [host.runnerId, host]));
  const hostIds = new Set(dockerHostById.keys());
  const machines = envs.filter((env) => !/^docker-[a-f0-9]{32}$/.test(env.id));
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
      wide
      actions={
        <Button aria-label="Add Runner" className="min-h-11" onClick={() => select({ kind: null })}>
          <Plus data-icon="inline-start" /> Add<span className="hidden sm:inline">Runner</span>
        </Button>
      }
    >
      {query.isPending ? (
        <Loading />
      ) : query.isError && !query.data ? (
        <Failure title="Could not load Runners" error={query.error} retry={() => void query.refetch()} />
      ) : (
        <>
          <MachineList
            foreground={foreground}
            filter={filter}
            onFilterChange={setFilter}
            runners={machines}
            dockerHostIds={hostIds}
            observedAt={query.dataUpdatedAt}
            bots={usersByEnv}
            version={serverVersion}
            open={(id, next) => select({ id, action: next })}
            test={runTest}
          />
          {filter === "all" && envs.some((env) => env.kind !== "runner") ? (
            <section className="mt-5 space-y-2">
              <h2 className="text-xs font-medium text-muted-foreground">Other connections</h2>
              <Panel className="divide-y divide-border">
                {envs
                  .filter((env) => env.kind !== "runner")
                  .map((env) => {
                    const probe = probes[env.id];
                    const attention = runnerAttention(env, serverVersion, probe);
                    const Icon = runnerChoices[env.kind].icon;

                    const metadata = [
                      runnerKindBadge(env),
                      env.kind === "ssh" ? formatSshTarget(env.config) : null,
                      probe?.platform,
                      probe?.arch,
                    ]
                      .filter(Boolean)
                      .join(" · ");

                    return (
                      <div key={env.id} className="flex items-center gap-1 px-3 py-2 sm:gap-3">
                        <Button
                          variant="ghost"
                          aria-label={`Edit ${env.name}`}
                          className="h-auto min-h-11 min-w-0 flex-1 justify-start rounded-md px-0 text-left"
                          onClick={() => select({ id: env.id })}
                        >
                          <Icon />
                          <span className="min-w-0">
                            <span className="block truncate">{env.name}</span>
                            <span className="block truncate text-xs font-normal text-muted-foreground">
                              {metadata}
                            </span>
                            {attention ? (
                              <StatusBadge
                                size="sm"
                                status="needs_attention"
                                label={attention.label}
                                tone={attention.tone}
                              />
                            ) : null}
                          </span>
                        </Button>
                        <span className="flex w-22 justify-center">
                          <BotAvatarStack bots={usersByEnv.get(env.id) ?? []} />
                        </span>
                        <Button
                          size="icon"
                          variant="ghost"
                          className="size-11"
                          aria-label={`Test ${env.name}`}
                          disabled={pendingTest === env.id}
                          onClick={() => {
                            select({ id: env.id });

                            if (env.kind === "ssh") runTest(env.id);
                          }}
                        >
                          <Terminal />
                        </Button>
                        <ChevronRight className="pointer-events-none size-4 text-muted-foreground" />
                      </div>
                    );
                  })}
              </Panel>
            </section>
          ) : null}
          <ActiveDockerInstances data={docker} runners={envs} />
          <div className="mt-4">
            <RunnerPreviews />
          </div>
          {selectedId && selectedId !== "local" && !selected ? (
            <p className="mt-3 text-sm text-muted-foreground">No Runner with that ID.</p>
          ) : null}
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
          dockerAvailable={Boolean(docker.hosts.data)}
          dockerHost={selected ? dockerHostById.get(selected.id) : undefined}
          dockerHostEpoch={selected ? (docker.hosts.data?.hostEpochs[selected.id] ?? 0) : 0}
          onDockerChanged={async () => {
            await Promise.all([docker.hosts.refetch(), docker.instances.refetch()]);
          }}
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
