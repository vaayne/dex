import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeft, CheckCircle2, Circle, Copy, RefreshCw, SquareTerminal, XCircle } from "lucide-react";
import {
  checkDockerRunnerHostMutation,
  configureDockerRunnerHostMutation,
  createRunnerMutation,
  destroyDockerRunnerMutation,
  listDockerRunnerHostsQueryKey,
  listDockerRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { listDockerRunnerHosts } from "../api/generated/sdk.gen";
import type {
  DockerRunnerHost,
  DockerRunnerHostCandidate,
  DockerRunnerHostCheck,
  DockerRunnerInstance,
  Runner,
  RunnerInput,
} from "../api/generated/types.gen";
import { useApp } from "../lib/app-state";
import {
  DOCKER_BUILD_PROFILES,
  DOCKER_IMAGE_ID_EXAMPLE,
  type DockerBuildProfile,
  classifyDockerHostStatus,
  defaultDockerOrigin,
  normalizeDockerOrigin,
  validateDockerImageId,
  validateDockerOrigin,
} from "../lib/docker-runners";
import { refreshRunners } from "../lib/queries";
import { slugifyRunnerId, validateRunnerId, validateRunnerName } from "../lib/runners";
import { Confirm } from "./confirm";
import { AdaptiveOverlay } from "./dialog";
import { Failure, Loading, Spinner } from "./feedback";
import { Field, Input, RadioSegments, Select } from "./form";
import { Mono, Panel } from "./page";
import { RunnerInstall } from "./runner-install";
import { Button, buttonVariants } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";

type OverlayState =
  | { mode: "setup" }
  | { mode: "pair"; host: DockerRunnerHost }
  | { mode: "edit"; host: DockerRunnerHost };

export function useDockerRunners(foreground: boolean) {
  const hosts = useQuery({
    queryKey: listDockerRunnerHostsQueryKey(),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await listDockerRunnerHosts({ signal });

      // The Owner endpoints require token authentication.
      if (response?.status === 403) return null;

      if (!data) throw error;

      return data;
    },
    enabled: foreground,
    retry: false,
    staleTime: 0,
    refetchInterval: ({ state }) => (state.data ? 10000 : false),
  });

  const instances = useQuery({
    ...listDockerRunnersOptions(),
    enabled: foreground && Boolean(hosts.data?.hosts.length),
    staleTime: 0,
    refetchInterval: 10000,
  });

  return { hosts, instances };
}

const EMPTY_MACHINES: readonly Runner[] = [];

export function DockerRunners({
  data,
  machines = EMPTY_MACHINES,
}: {
  data: ReturnType<typeof useDockerRunners>;
  machines?: readonly Runner[];
}) {
  const [overlay, setOverlay] = useState<OverlayState | null>(null);
  const [destroying, setDestroying] = useState<DockerRunnerInstance | null>(null);
  const [checks, setChecks] = useState<Record<string, DockerRunnerHostCheck>>({});
  const [checkErrors, setCheckErrors] = useState<Record<string, Error>>({});
  const hostsTitle = useId();
  const instancesTitle = useId();
  const { hosts, instances } = data;

  const destroy = useMutation({
    ...destroyDockerRunnerMutation(),
    onSuccess: () => setDestroying(null),
    onSettled: async () => {
      await Promise.all([hosts.refetch(), instances.refetch(), refreshRunners()]);
    },
  });

  const hostCheck = useMutation({
    ...checkDockerRunnerHostMutation(),
    onSuccess: (result, { path }) => {
      recordCheck(path.runnerId, result);
    },
    onError: (error, { path }) => {
      const normalized = error instanceof Error ? error : new Error(String(error));
      setCheckErrors((current) => ({ ...current, [path.runnerId]: normalized }));
    },
  });

  const hostFailure = hosts.isError ? (
    <Failure title="Could not load Docker hosts" error={hosts.error} retry={() => void hosts.refetch()} />
  ) : null;

  if (!hosts.data) return hostFailure;

  const { hosts: configured, candidates } = hosts.data;
  const hostNames = new Map(configured.map((host) => [host.runnerId, host.name]));
  const candidateIds = new Set(candidates.map((candidate) => candidate.runnerId));
  const pairedMachines = machines.filter((env) => env.kind === "runner" && !candidateIds.has(env.id));
  const canStartTask = configured.some((host) => host.online && checks[host.runnerId]?.ready !== false);

  function recordCheck(runnerId: string, result: DockerRunnerHostCheck) {
    setCheckErrors((current) => {
      const next = { ...current };
      delete next[runnerId];

      return next;
    });
    setChecks((current) => ({ ...current, [runnerId]: result }));
  }

  function clearCheck(runnerId: string) {
    setChecks((current) => {
      const next = { ...current };
      delete next[runnerId];

      return next;
    });
    setCheckErrors((current) => {
      const next = { ...current };
      delete next[runnerId];

      return next;
    });
  }

  return (
    <div className="mt-5 space-y-4">
      {hostFailure}
      <section aria-labelledby={hostsTitle} className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0 space-y-0.5">
            <h2 id={hostsTitle} className="text-sm font-semibold">
              Docker Hosts
            </h2>
            <p className="text-xs text-muted-foreground">
              Dedicated Linux machines with rootless Docker create ephemeral containers for Tasks.
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {canStartTask ? (
              <Link
                to="/board"
                search={{ newTask: "ephemeral" }}
                className={buttonVariants({ variant: "outline", className: "min-h-11" })}
              >
                Create ephemeral task
              </Link>
            ) : null}
            <Button
              variant={configured.length ? "outline" : "default"}
              className="min-h-11"
              onClick={() => setOverlay({ mode: "setup" })}
            >
              {configured.length ? "Add Docker host" : "Set up Docker host"}
            </Button>
          </div>
        </div>
        <Panel className="divide-y divide-border">
          {configured.length ? (
            configured.map((host) => {
              const check = checks[host.runnerId];
              const checkError = checkErrors[host.runnerId];
              const checking = hostCheck.isPending && hostCheck.variables?.path.runnerId === host.runnerId;
              const status = classifyDockerHostStatus(host, check);

              return (
                <div key={host.runnerId} className="space-y-2 p-3">
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        <h3 className="text-sm font-medium wrap-anywhere">{host.name}</h3>
                        <StatusBadge
                          size="sm"
                          status={status.stage === "ready" ? "done" : "needs_attention"}
                          label={status.label}
                          tone={status.tone}
                        />
                      </div>
                      <p className="text-xs text-muted-foreground wrap-anywhere">{host.origin}</p>
                      <p className="font-mono text-xs text-muted-foreground wrap-anywhere">{host.imageId}</p>
                      <p className="text-xs text-muted-foreground">
                        {host.instanceCount} {host.instanceCount === 1 ? "instance" : "instances"}
                      </p>
                    </div>
                    <div className="flex flex-wrap items-center gap-2">
                      {!host.online ? (
                        <Button
                          variant="default"
                          size="sm"
                          className="min-h-11"
                          onClick={() => setOverlay({ mode: "pair", host })}
                        >
                          Pair host
                        </Button>
                      ) : (
                        <>
                          <Button
                            variant="outline"
                            size="sm"
                            className="min-h-11"
                            disabled={checking}
                            onClick={() => hostCheck.mutate({ path: { runnerId: host.runnerId } })}
                          >
                            {checking ? <Spinner /> : <RefreshCw data-icon="inline-start" />}
                            {checking ? "Checking…" : check ? "Re-check" : "Check host"}
                          </Button>
                          <Button
                            variant="ghost"
                            size="sm"
                            className="min-h-11"
                            onClick={() => setOverlay({ mode: "pair", host })}
                          >
                            Renew pairing
                          </Button>
                        </>
                      )}
                      <Button
                        variant="ghost"
                        size="sm"
                        className="min-h-11"
                        onClick={() => setOverlay({ mode: "edit", host })}
                      >
                        Edit
                      </Button>
                    </div>
                  </div>
                  {host.online && check && !check.ready ? (
                    <div
                      role="alert"
                      className="rounded-dex-row border border-border bg-orange-tint px-3 py-2 text-xs text-foreground"
                    >
                      {check.message}
                    </div>
                  ) : null}
                  {checkError ? (
                    <Failure
                      title="Could not verify Docker host"
                      error={checkError}
                      retry={() => hostCheck.mutate({ path: { runnerId: host.runnerId } })}
                    />
                  ) : null}
                </div>
              );
            })
          ) : (
            <div className="space-y-2 p-3.5">
              <p className="text-sm font-medium">No Docker hosts configured yet.</p>
              <p className="text-sm text-muted-foreground">
                {candidates.length > 0
                  ? `You have ${candidates.length} unpaired HTTPS ${candidates.length === 1 ? "machine" : "machines"} ready to reserve as a Docker host, or you can create a new dedicated Linux host.`
                  : pairedMachines.length > 0
                    ? "Existing paired machines stay reserved for ordinary sessions. Create a new dedicated Linux host and configure it here before pairing."
                    : "Create a dedicated Linux host, build the local runner image on that machine, and pair it in one guided flow."}
              </p>
            </div>
          )}
        </Panel>
      </section>
      <section aria-labelledby={instancesTitle} className="space-y-2">
        <h2 id={instancesTitle} className="text-sm font-semibold">
          Active Docker Instances
        </h2>
        {instances.isError ? (
          <Failure
            title="Could not load Docker instances"
            error={instances.error}
            retry={() => void instances.refetch()}
          />
        ) : configured.length && instances.isPending ? (
          <Loading />
        ) : (
          <Panel className="divide-y divide-border">
            {instances.data?.runners.length ? (
              instances.data.runners.map((instance) => (
                <div
                  key={instance.runnerId}
                  className="flex flex-wrap items-center justify-between gap-3 p-3"
                >
                  <div className="min-w-0 space-y-1">
                    <h3 className="font-mono text-xs font-medium wrap-anywhere">{instance.runnerId}</h3>
                    <p className="text-sm text-muted-foreground wrap-anywhere">
                      {hostNames.get(instance.hostId) ?? instance.hostId}
                    </p>
                    <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground capitalize">
                      {instance.phase === "ready" ? (
                        <span>ready</span>
                      ) : (
                        <StatusBadge size="sm" status="needs_attention" label={instance.phase} />
                      )}
                      {instance.state === "running" ? (
                        <span>running</span>
                      ) : (
                        <StatusBadge size="sm" status="needs_attention" label={instance.state} />
                      )}
                      <Online online={instance.online} />
                    </div>
                  </div>
                  <Button
                    variant="destructive"
                    className="min-h-11"
                    onClick={() => {
                      destroy.reset();
                      setDestroying(instance);
                    }}
                  >
                    Destroy
                  </Button>
                </div>
              ))
            ) : (
              <p className="p-3 text-sm text-muted-foreground">No active Docker instances.</p>
            )}
          </Panel>
        )}
      </section>
      {overlay ? (
        <DockerHostWizard
          mode={overlay.mode}
          initialHost={overlay.mode === "setup" ? undefined : overlay.host}
          configuredHosts={configured}
          candidates={candidates}
          pairedMachines={pairedMachines}
          checks={checks}
          onCheckResult={recordCheck}
          onClearCheck={clearCheck}
          onRefresh={async () => {
            await Promise.all([hosts.refetch(), refreshRunners()]);
          }}
          onClose={() => setOverlay(null)}
        />
      ) : null}
      {destroying ? (
        <Confirm
          title="Destroy Docker instance?"
          description={`This permanently destroys the container and its local files for ${destroying.runnerId}.`}
          confirmLabel="Destroy permanently"
          pending={destroy.isPending}
          error={destroy.error}
          onCancel={() => setDestroying(null)}
          onConfirm={() => destroy.mutate({ path: { runnerId: destroying.runnerId } })}
        />
      ) : null}
    </div>
  );
}

function Online({ online }: { online: boolean }) {
  return online ? (
    <span className="text-xs text-muted-foreground">Online</span>
  ) : (
    <StatusBadge size="sm" status="offline" tone="notice" />
  );
}

type WizardStep = "host" | "config" | "pair";

function DockerHostWizard({
  mode,
  initialHost,
  configuredHosts,
  candidates,
  pairedMachines,
  checks,
  onCheckResult,
  onClearCheck,
  onRefresh,
  onClose,
}: {
  mode: OverlayState["mode"];
  initialHost?: DockerRunnerHost;
  configuredHosts: readonly DockerRunnerHost[];
  candidates: readonly DockerRunnerHostCandidate[];
  pairedMachines: readonly Runner[];
  checks: Record<string, DockerRunnerHostCheck>;
  onCheckResult: (runnerId: string, result: DockerRunnerHostCheck) => void;
  onClearCheck: (runnerId: string) => void;
  onRefresh: () => Promise<void>;
  onClose: () => void;
}) {
  const { notify } = useApp();
  const formId = useId();

  const [step, setStep] = useState<WizardStep>(
    mode === "pair" ? "pair" : mode === "edit" ? "config" : "host",
  );

  const [source, setSource] = useState<"existing" | "new">(candidates.length > 0 ? "existing" : "new");
  const [selectedCandidateId, setSelectedCandidateId] = useState(candidates[0]?.runnerId ?? "");
  const [hostName, setHostName] = useState("");
  const [customId, setCustomId] = useState("");
  const [createdHost, setCreatedHost] = useState<{ runnerId: string; name: string } | null>(null);
  const [profile, setProfile] = useState<DockerBuildProfile>("base");
  const [imageId, setImageId] = useState(initialHost?.imageId ?? "");

  const [origin, setOrigin] = useState(() =>
    initialHost ? initialHost.origin : defaultDockerOrigin(window.location.origin),
  );

  const [triedHost, setTriedHost] = useState(false);
  const [triedConfig, setTriedConfig] = useState(false);
  const [showRenewPairing, setShowRenewPairing] = useState(false);

  const [savedHost, setSavedHost] = useState<{ runnerId: string; name: string; origin: string } | null>(
    initialHost
      ? { runnerId: initialHost.runnerId, name: initialHost.name, origin: initialHost.origin }
      : null,
  );

  const createRunner = useMutation({ ...createRunnerMutation() });
  const configureHost = useMutation({ ...configureDockerRunnerHostMutation() });

  const checkHost = useMutation({
    ...checkDockerRunnerHostMutation(),
    onSuccess: (result, { path }) => {
      onCheckResult(path.runnerId, result);
    },
  });

  const liveHost = savedHost
    ? configuredHosts.find((item) => item.runnerId === savedHost.runnerId)
    : undefined;

  const activeHostId = savedHost?.runnerId;
  const activeHostName = liveHost?.name ?? savedHost?.name ?? "";
  const activeOrigin = liveHost?.origin ?? savedHost?.origin ?? origin;
  const isOnline = Boolean(liveHost?.online);
  const check = activeHostId ? checks[activeHostId] : undefined;

  // Poll faster while waiting for the host to pair in Step 3.
  useEffect(() => {
    if (step !== "pair" || isOnline) return;

    const timer = window.setInterval(() => {
      void onRefresh();
    }, 3000);

    return () => window.clearInterval(timer);
  }, [step, isOnline, onRefresh]);

  // Automatically verify readiness once the host comes online in Step 3.
  const autoChecked = useRef<string | null>(null);

  useEffect(() => {
    if (step !== "pair" || !activeHostId || !isOnline || check || checkHost.isPending) return;

    if (autoChecked.current === activeHostId) return;

    autoChecked.current = activeHostId;
    checkHost.mutate({ path: { runnerId: activeHostId } });
  }, [step, activeHostId, isOnline, check, checkHost]);

  const effectiveSource = candidates.length > 0 ? source : "new";
  const selectedCandidate = candidates.find((c) => c.runnerId === selectedCandidateId) ?? candidates[0];
  const nameError = effectiveSource === "new" ? validateRunnerName(hostName) : undefined;
  const idError = effectiveSource === "new" ? validateRunnerId(customId) : undefined;
  const imageError = validateDockerImageId(imageId);
  const originError = validateDockerOrigin(origin);
  const pending = createRunner.isPending || configureHost.isPending;

  async function copyBuildCommand() {
    const command = DOCKER_BUILD_PROFILES[profile].command;

    try {
      await navigator.clipboard.writeText(command);
      notify("Copied build command.");
    } catch {
      notify("Copy the build command from the box above.");
    }
  }

  function continueFromHost() {
    setTriedHost(true);

    if (effectiveSource === "existing") {
      if (!selectedCandidate) return;
    } else if (nameError || idError) {
      return;
    }

    setStep("config");
  }

  async function saveConfiguration() {
    setTriedConfig(true);

    if (pending || imageError || originError) return;

    const normalizedOrigin = normalizeDockerOrigin(origin);
    const trimmedImage = imageId.trim();
    let targetId = savedHost?.runnerId ?? initialHost?.runnerId ?? createdHost?.runnerId;
    let targetName = savedHost?.name ?? initialHost?.name ?? createdHost?.name;

    if (!targetId) {
      if (effectiveSource === "existing" && selectedCandidate) {
        targetId = selectedCandidate.runnerId;
        targetName = selectedCandidate.name;
      } else {
        try {
          const body: RunnerInput = {
            name: hostName.trim(),
            kind: "runner",
            config: {},
          };

          if (customId.trim()) {
            body.id = customId.trim();
          }

          const saved = await createRunner.mutateAsync({ body });

          targetId = saved.id;
          targetName = saved.name;
          setCreatedHost({ runnerId: saved.id, name: saved.name });
        } catch {
          return;
        }
      }
    }

    try {
      await configureHost.mutateAsync({
        path: { runnerId: targetId },
        body: { imageId: trimmedImage, origin: normalizedOrigin },
      });
    } catch {
      return;
    }

    onClearCheck(targetId);
    autoChecked.current = null;
    setSavedHost({ runnerId: targetId, name: targetName ?? targetId, origin: normalizedOrigin });
    await onRefresh();
    setStep("pair");
  }

  const title =
    mode === "edit"
      ? `Edit ${initialHost?.name ?? "Docker host"}`
      : mode === "pair"
        ? `Pair ${initialHost?.name ?? "Docker host"}`
        : "Set up Docker host";

  const stepIndex = step === "host" ? 1 : step === "config" ? 2 : 3;

  return (
    <AdaptiveOverlay
      title={title}
      pending={pending}
      wide
      onClose={onClose}
      footer={
        step === "host" ? (
          <>
            <Button variant="secondary" onClick={onClose}>
              Cancel
            </Button>
            <Button type="button" onClick={continueFromHost}>
              Next: Image &amp; HTTPS
            </Button>
          </>
        ) : step === "config" ? (
          <>
            {mode === "setup" && !createdHost ? (
              <Button variant="ghost" className="mr-auto" disabled={pending} onClick={() => setStep("host")}>
                <ArrowLeft data-icon="inline-start" /> Back
              </Button>
            ) : null}
            <Button variant="secondary" disabled={pending} onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" form={formId} disabled={pending}>
              {pending ? "Saving…" : mode === "edit" ? "Save & verify" : "Save & continue to pairing"}
            </Button>
          </>
        ) : (
          <>
            <Button variant="secondary" onClick={onClose}>
              Done
            </Button>
            {check?.ready ? (
              <Link
                to="/board"
                search={{ newTask: "ephemeral" }}
                className={buttonVariants({ variant: "default" })}
                onClick={onClose}
              >
                Create ephemeral task
              </Link>
            ) : null}
          </>
        )
      }
    >
      <div className="space-y-4">
        {mode === "setup" ? (
          <ol
            aria-label="Setup steps"
            className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground"
          >
            {(
              [
                [1, "Dedicated host"],
                [2, "Image & HTTPS"],
                [3, "Pair & verify"],
              ] as const
            ).map(([index, label]) => (
              <li
                key={index}
                aria-current={stepIndex === index ? "step" : undefined}
                className={
                  stepIndex === index
                    ? "font-semibold text-foreground"
                    : stepIndex > index
                      ? "text-foreground"
                      : undefined
                }
              >
                {index}. {label}
              </li>
            ))}
          </ol>
        ) : null}

        {step === "host" ? (
          <div className="space-y-4">
            <p className="text-sm text-muted-foreground">
              A dedicated Linux machine runs rootless Docker to create fresh, ephemeral containers for Tasks.
            </p>
            <div className="rounded-dex-row border border-border bg-orange-tint p-3 text-sm">
              <p className="font-medium text-foreground">Configure before pairing</p>
              <p className="mt-1 text-xs text-muted-foreground">
                Once saved as a Docker host, this machine is reserved for Docker management and cannot run
                ordinary Bot sessions or CLI providers.
              </p>
            </div>

            {candidates.length > 0 ? (
              <RadioSegments
                label="Host source"
                value={effectiveSource}
                options={[
                  { label: `Unpaired machine (${candidates.length})`, value: "existing" },
                  { label: "Create new host", value: "new" },
                ]}
                onChange={setSource}
              />
            ) : null}

            {effectiveSource === "existing" ? (
              <Field
                label="Unpaired HTTPS machine"
                hint="Only HTTPS Outbound Runners that have never received a pairing code appear here."
              >
                {({ id }) => (
                  <Select
                    id={id}
                    className="min-h-11"
                    value={selectedCandidate?.runnerId ?? ""}
                    onChange={(event) => setSelectedCandidateId(event.target.value)}
                  >
                    {candidates.map((candidate) => (
                      <option key={candidate.runnerId} value={candidate.runnerId}>
                        {candidate.name}
                      </option>
                    ))}
                  </Select>
                )}
              </Field>
            ) : (
              <div className="space-y-3">
                <Field
                  label="Host name"
                  hint="Dex saves an unpaired HTTPS machine first, then reserves it as a Docker host before issuing any pairing code."
                  error={triedHost ? nameError : undefined}
                >
                  {(ids) => (
                    <Input
                      {...ids}
                      className="min-h-11"
                      maxLength={60}
                      placeholder="Linux Docker Host"
                      value={hostName}
                      onChange={(event) => setHostName(event.target.value)}
                    />
                  )}
                </Field>
                <details className="space-y-2" open={(triedHost && Boolean(idError)) || undefined}>
                  <summary className="cursor-pointer text-xs font-medium text-muted-foreground">
                    Advanced ID
                  </summary>
                  <Field
                    label="Runner ID"
                    hint="Generated automatically if blank. Fixed after creation."
                    error={customId.trim() || triedHost ? idError : undefined}
                  >
                    {(ids) => (
                      <Input
                        {...ids}
                        className="min-h-11 font-mono"
                        maxLength={32}
                        spellCheck={false}
                        placeholder={slugifyRunnerId(hostName) || "Automatic"}
                        value={customId}
                        onChange={(event) => setCustomId(event.target.value)}
                      />
                    )}
                  </Field>
                </details>
              </div>
            )}

            {pairedMachines.length > 0 ? (
              <p className="text-xs text-muted-foreground">
                {pairedMachines.length} already-paired ordinary{" "}
                {pairedMachines.length === 1 ? "machine is" : "machines are"} excluded. Dex never converts an
                ordinary machine into a Docker host automatically.
              </p>
            ) : null}
          </div>
        ) : null}

        {step === "config" ? (
          <form
            id={formId}
            className="space-y-4"
            noValidate
            onSubmit={(event) => {
              event.preventDefault();
              void saveConfiguration();
            }}
          >
            <div className="space-y-2 rounded-dex-row border border-border bg-card p-3">
              <div className="space-y-1">
                <p className="text-sm font-medium">Build the runner image on the dedicated Linux host</p>
                <p className="text-xs text-muted-foreground">
                  Run this command on the dedicated Linux host inside the matching Dex checkout directory
                  using its rootless Docker daemon.
                </p>
              </div>
              <RadioSegments
                label="Image profile"
                value={profile}
                options={[
                  { label: DOCKER_BUILD_PROFILES.base.label, value: "base" },
                  { label: DOCKER_BUILD_PROFILES.dex.label, value: "dex" },
                ]}
                onChange={setProfile}
              />
              <p className="text-xs text-muted-foreground">{DOCKER_BUILD_PROFILES[profile].summary}</p>
              <div className="dark space-y-2 rounded-lg border border-border bg-background p-3 text-foreground">
                <div className="flex items-center justify-between gap-2">
                  <span className="flex items-center gap-2 text-xs font-medium">
                    <SquareTerminal className="size-4" aria-hidden /> Dedicated Linux host · Dex checkout
                  </span>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    aria-label="Copy build command"
                    onClick={() => void copyBuildCommand()}
                  >
                    <Copy data-icon="inline-start" /> Copy
                  </Button>
                </div>
                <code className="block font-mono text-xs wrap-anywhere select-all">
                  {DOCKER_BUILD_PROFILES[profile].command}
                </code>
              </div>
              <p className="text-xs text-muted-foreground">
                Copy the last line printed by the build, for example{" "}
                <Mono>{DOCKER_IMAGE_ID_EXAMPLE.slice(0, 23)}…</Mono> (full 64-character sha256 digest).
              </p>
            </div>

            <Field
              label="Image ID"
              hint={
                imageId.trim() && !imageError
                  ? "Valid full sha256 digest. Dex pins this exact local image and never pulls images."
                  : "Dex pins this exact local image ID (--pull=never) and never pulls from a registry."
              }
              error={imageId.trim() || triedConfig ? imageError : undefined}
            >
              {(ids) => (
                <Input
                  {...ids}
                  name="imageId"
                  className="min-h-11 font-mono"
                  spellCheck={false}
                  placeholder="sha256:a8f3c6b7…"
                  value={imageId}
                  onChange={(event) => setImageId(event.target.value)}
                />
              )}
            </Field>

            <Field
              label="Dex HTTPS Origin"
              hint="The HTTPS address that containers on the Linux host use to connect back to Dex."
              error={origin.trim() || triedConfig ? originError : undefined}
            >
              {(ids) => (
                <Input
                  {...ids}
                  name="origin"
                  type="url"
                  className="min-h-11"
                  spellCheck={false}
                  placeholder="https://dex.example.org"
                  value={origin}
                  onChange={(event) => setOrigin(event.target.value)}
                />
              )}
            </Field>

            {createRunner.isError ? (
              <Failure title="Could not create dedicated host" error={createRunner.error} />
            ) : null}
            {configureHost.isError ? (
              <Failure title="Could not save Docker host" error={configureHost.error} />
            ) : null}
          </form>
        ) : null}

        {step === "pair" && activeHostId ? (
          <div className="space-y-4" aria-live="polite">
            <div className="space-y-2 rounded-dex-row border border-border bg-card p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="text-sm font-medium wrap-anywhere">{activeHostName}</p>
                <StatusBadge
                  size="sm"
                  status={check?.ready ? "done" : "needs_attention"}
                  label={classifyDockerHostStatus({ online: isOnline }, check).label}
                  tone={classifyDockerHostStatus({ online: isOnline }, check).tone}
                />
              </div>
              <ul className="space-y-1.5 text-xs">
                <StageItem state="done" label="Saved and reserved as Docker management host" />
                <StageItem
                  state={isOnline ? "done" : "pending"}
                  label={isOnline ? "Connected online to Dex" : "Waiting for host to pair and come online"}
                />
                <StageItem
                  state={
                    !isOnline
                      ? "idle"
                      : checkHost.isPending
                        ? "pending"
                        : check?.ready
                          ? "done"
                          : check || checkHost.isError
                            ? "error"
                            : "idle"
                  }
                  label={
                    !isOnline
                      ? "Host checks (Linux agent, rootless Docker, pinned image — run once online)"
                      : checkHost.isPending
                        ? "Checking Linux dex-agent, rootless Docker, and pinned image…"
                        : check?.ready
                          ? "Host checks passed (Linux agent, rootless Docker, and pinned image verified)"
                          : check
                            ? check.message
                            : "Run host checks"
                  }
                />
              </ul>
              {isOnline && check?.ready ? (
                <p className="text-xs text-muted-foreground">
                  Host checks only verify the Linux host. Create a first ephemeral Task to confirm containers
                  can reach {activeOrigin}.
                </p>
              ) : null}
            </div>

            {isOnline && check ? (
              <div className="space-y-2 rounded-dex-row border border-border p-3">
                <p className="text-xs font-medium text-muted-foreground">Host verification</p>
                <ul className="space-y-1 text-xs">
                  <StageItem state={check.linuxAgent ? "done" : "error"} label="Current Linux dex-agent" />
                  <StageItem
                    state={check.linuxAgent ? (check.rootlessDocker ? "done" : "error") : "idle"}
                    label="Dedicated rootless Docker daemon"
                  />
                  <StageItem
                    state={
                      check.linuxAgent && check.rootlessDocker
                        ? check.imagePresent
                          ? "done"
                          : "error"
                        : "idle"
                    }
                    label="Pinned local image available"
                  />
                </ul>
                <div className="flex flex-wrap items-center gap-2 pt-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={checkHost.isPending}
                    onClick={() => checkHost.mutate({ path: { runnerId: activeHostId } })}
                  >
                    {checkHost.isPending ? <Spinner /> : <RefreshCw data-icon="inline-start" />}
                    Re-check
                  </Button>
                  {!check.ready ? (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => {
                        setStep("config");
                      }}
                    >
                      Edit image / origin
                    </Button>
                  ) : null}
                </div>
              </div>
            ) : null}

            {checkHost.isError ? (
              <Failure
                title="Could not verify Docker host"
                error={checkHost.error}
                retry={() => checkHost.mutate({ path: { runnerId: activeHostId } })}
              />
            ) : null}

            {!isOnline || showRenewPairing ? (
              <div className="space-y-2">
                <RunnerInstall
                  runnerId={activeHostId}
                  origin={activeOrigin}
                  dedicatedDocker
                  autoIssue={!isOnline}
                />
                {!isOnline ? (
                  <p className="flex items-center gap-2 text-xs text-muted-foreground">
                    <Spinner /> Waiting for {activeHostName} to connect. You can close this dialog and resume
                    pairing later from Docker Hosts.
                  </p>
                ) : null}
              </div>
            ) : (
              <Button type="button" size="sm" variant="ghost" onClick={() => setShowRenewPairing(true)}>
                Renew pairing command
              </Button>
            )}
          </div>
        ) : null}
      </div>
    </AdaptiveOverlay>
  );
}

function StageItem({ state, label }: { state: "done" | "pending" | "error" | "idle"; label: string }) {
  return (
    <li className="flex items-start gap-2">
      {state === "done" ? (
        <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-green" aria-hidden />
      ) : state === "error" ? (
        <XCircle className="mt-0.5 size-4 shrink-0 text-red" aria-hidden />
      ) : state === "pending" ? (
        <Spinner className="mt-0.5 shrink-0" />
      ) : (
        <Circle className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
      )}
      <span className={state === "idle" ? "text-muted-foreground" : "text-foreground"}>{label}</span>
    </li>
  );
}
