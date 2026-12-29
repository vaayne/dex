import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeft, CheckCircle2, Circle, Copy, RefreshCw, SquareTerminal, XCircle } from "lucide-react";
import {
  configureDockerRunnerHostMutation,
  createRunnerMutation,
  destroyDockerRunnerMutation,
  listDockerRunnerHostsQueryKey,
  listDockerRunnersOptions,
  revokeRunnerMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { checkDockerRunnerHost, listDockerRunnerHosts } from "../api/generated/sdk.gen";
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
import { errorText, refreshRunners } from "../lib/queries";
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
  const offlineCounts = useRef<Map<string, number>>(new Map());
  const wasOnline = useRef<Map<string, boolean>>(new Map());

  const hosts = useQuery({
    queryKey: listDockerRunnerHostsQueryKey(),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await listDockerRunnerHosts({ signal });

      // The Owner endpoints require token authentication.
      if (response?.status === 403) return null;

      if (!data) throw error;

      const hostEpochs: Record<string, number> = {};

      for (const host of data.hosts) {
        const prevOnline = wasOnline.current.get(host.runnerId);
        let count = offlineCounts.current.get(host.runnerId) ?? 0;

        if (!host.online && prevOnline !== false) {
          count += 1;
          offlineCounts.current.set(host.runnerId, count);
        }

        wasOnline.current.set(host.runnerId, host.online);
        hostEpochs[host.runnerId] = count;
      }

      return { ...data, hostEpochs };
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

type CheckState =
  | { kind: "ok"; result: DockerRunnerHostCheck; fingerprint: string; seq: number }
  | { kind: "error"; error: string; fingerprint: string; seq: number };

type HostCheckRequest = { runnerId: string; fingerprint: string; seq: number };

function hostCheckFingerprint(host: Pick<DockerRunnerHost, "imageId" | "origin">, epoch: number): string {
  return `${host.imageId}\0${host.origin}\0${epoch}`;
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
  const [checkStates, setCheckStates] = useState<Record<string, CheckState>>({});
  const checkSeq = useRef(0);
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

  const hostEpochs = hosts.data?.hostEpochs ?? {};

  function currentFingerprint(runnerId: string): string {
    const host = hosts.data?.hosts.find((item) => item.runnerId === runnerId);

    if (!host) return "";

    return hostCheckFingerprint(host, hostEpochs[runnerId] ?? 0);
  }

  const hostCheck = useMutation({
    mutationFn: async ({ runnerId }: HostCheckRequest) => {
      const { data: result } = await checkDockerRunnerHost({ path: { runnerId }, throwOnError: true });

      return result;
    },
    onSuccess: (result, { runnerId, fingerprint, seq }) => {
      setCheckStates((current) => {
        const existing = current[runnerId];

        if (existing && existing.seq > seq) return current;

        return { ...current, [runnerId]: { kind: "ok", result, fingerprint, seq } };
      });
    },
    onError: (error, { runnerId, fingerprint, seq }) => {
      const message = errorText(error);
      setCheckStates((current) => {
        const existing = current[runnerId];

        if (existing && existing.seq > seq) return current;

        return { ...current, [runnerId]: { kind: "error", error: message, fingerprint, seq } };
      });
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

  const validChecks: Record<string, DockerRunnerHostCheck> = {};
  const validCheckErrors: Record<string, string> = {};

  for (const host of configured) {
    if (!host.online) continue;

    const fingerprint = hostCheckFingerprint(host, hostEpochs[host.runnerId] ?? 0);
    const entry = checkStates[host.runnerId];

    if (!entry || entry.fingerprint !== fingerprint) continue;

    if (entry.kind === "ok") {
      validChecks[host.runnerId] = entry.result;
    } else {
      validCheckErrors[host.runnerId] = entry.error;
    }
  }

  const checkingHostId = hostCheck.isPending ? hostCheck.variables?.runnerId : undefined;

  const canStartTask = configured.some(
    (host) => host.online && validChecks[host.runnerId]?.ready !== false && !validCheckErrors[host.runnerId],
  );

  function runHostCheck(runnerId: string) {
    const fingerprint = currentFingerprint(runnerId);

    if (!fingerprint) return;

    const seq = ++checkSeq.current;
    hostCheck.mutate({ runnerId, fingerprint, seq });
  }

  function clearCheck(runnerId: string) {
    setCheckStates((current) => {
      if (!(runnerId in current)) return current;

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
              const check = validChecks[host.runnerId];
              const checkError = validCheckErrors[host.runnerId];
              const checking = checkingHostId === host.runnerId;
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
                          variant={host.paired ? "outline" : "default"}
                          size="sm"
                          className="min-h-11"
                          onClick={() => setOverlay({ mode: "pair", host })}
                        >
                          {host.paired ? "Reconnect" : "Pair host"}
                        </Button>
                      ) : (
                        <Button
                          variant="outline"
                          size="sm"
                          className="min-h-11"
                          disabled={checking}
                          onClick={() => runHostCheck(host.runnerId)}
                        >
                          {checking ? <Spinner /> : <RefreshCw data-icon="inline-start" />}
                          {checking ? "Checking…" : check ? "Re-check" : "Check host"}
                        </Button>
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
                      retry={() => runHostCheck(host.runnerId)}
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
          hostEpochs={hostEpochs}
          candidates={candidates}
          pairedMachines={pairedMachines}
          checks={validChecks}
          checkErrors={validCheckErrors}
          checkingHostId={checkingHostId}
          onRunCheck={runHostCheck}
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
  hostEpochs,
  candidates,
  pairedMachines,
  checks,
  checkErrors,
  checkingHostId,
  onRunCheck,
  onClearCheck,
  onRefresh,
  onClose,
}: {
  mode: OverlayState["mode"];
  initialHost?: DockerRunnerHost;
  configuredHosts: readonly DockerRunnerHost[];
  hostEpochs: Record<string, number>;
  candidates: readonly DockerRunnerHostCandidate[];
  pairedMachines: readonly Runner[];
  checks: Record<string, DockerRunnerHostCheck>;
  checkErrors: Record<string, string>;
  checkingHostId?: string;
  onRunCheck: (runnerId: string) => void;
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
  const [lockedCandidate, setLockedCandidate] = useState<DockerRunnerHostCandidate | null>(null);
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
  const [confirmRevoke, setConfirmRevoke] = useState(false);
  const [revokedInDialog, setRevokedInDialog] = useState(false);

  const [savedHost, setSavedHost] = useState<{ runnerId: string; name: string; origin: string } | null>(
    initialHost
      ? { runnerId: initialHost.runnerId, name: initialHost.name, origin: initialHost.origin }
      : null,
  );

  const createRunner = useMutation({ ...createRunnerMutation() });
  const configureHost = useMutation({ ...configureDockerRunnerHostMutation() });

  const liveHost = savedHost
    ? configuredHosts.find((item) => item.runnerId === savedHost.runnerId)
    : undefined;

  const activeHostId = savedHost?.runnerId;
  const activeHostName = liveHost?.name ?? savedHost?.name ?? "";
  const activeOrigin = liveHost?.origin ?? savedHost?.origin ?? origin;
  const isOnline = Boolean(liveHost?.online);
  const isPaired = Boolean(liveHost?.paired ?? initialHost?.paired ?? isOnline);
  const activeCheck = isOnline && activeHostId ? checks[activeHostId] : undefined;
  const activeCheckError = isOnline && activeHostId ? checkErrors[activeHostId] : undefined;
  const checkingActiveHost = Boolean(activeHostId && checkingHostId === activeHostId);

  const revokeHost = useMutation({
    ...revokeRunnerMutation(),
    onSuccess: async () => {
      setConfirmRevoke(false);
      setRevokedInDialog(true);
      await onRefresh();
      notify(`Revoked ${activeHostName}. Request a new pairing command when you are ready.`);
    },
  });

  const activeFingerprint =
    liveHost && activeHostId ? hostCheckFingerprint(liveHost, hostEpochs[activeHostId] ?? 0) : null;

  // Poll faster while waiting for the host to pair or reconnect in Step 3.
  useEffect(() => {
    if (step !== "pair" || isOnline) return;

    const timer = window.setInterval(() => {
      void onRefresh();
    }, 3000);

    return () => window.clearInterval(timer);
  }, [step, isOnline, onRefresh]);

  // Automatically verify readiness whenever the host comes online with a new connection epoch or config.
  const autoChecked = useRef<string | null>(null);

  useEffect(() => {
    if (
      step !== "pair" ||
      !activeHostId ||
      !isOnline ||
      !activeFingerprint ||
      activeCheck ||
      activeCheckError ||
      checkingActiveHost
    ) {
      return;
    }

    const checkKey = `${activeHostId}\0${activeFingerprint}`;

    if (autoChecked.current === checkKey) return;

    autoChecked.current = checkKey;
    onRunCheck(activeHostId);
  }, [
    step,
    activeHostId,
    isOnline,
    activeFingerprint,
    activeCheck,
    activeCheckError,
    checkingActiveHost,
    onRunCheck,
  ]);

  const effectiveSource = candidates.length > 0 ? source : "new";
  const selectedCandidate = candidates.find((c) => c.runnerId === selectedCandidateId) ?? candidates[0];

  const lockedCandidateMissing =
    mode === "setup" &&
    !savedHost &&
    lockedCandidate !== null &&
    !candidates.some((c) => c.runnerId === lockedCandidate.runnerId);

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

      setLockedCandidate(selectedCandidate);
      setCreatedHost(null);
    } else {
      if (nameError || idError) return;

      setLockedCandidate(null);
    }

    setStep("config");
  }

  async function saveConfiguration() {
    setTriedConfig(true);

    if (pending || imageError || originError || lockedCandidateMissing) return;

    const normalizedOrigin = normalizeDockerOrigin(origin);
    const trimmedImage = imageId.trim();
    let targetId = savedHost?.runnerId ?? initialHost?.runnerId;
    let targetName = savedHost?.name ?? initialHost?.name;

    if (!targetId) {
      if (lockedCandidate !== null) {
        if (!candidates.some((c) => c.runnerId === lockedCandidate.runnerId)) {
          return;
        }

        targetId = lockedCandidate.runnerId;
        targetName = lockedCandidate.name;
      } else if (createdHost) {
        targetId = createdHost.runnerId;
        targetName = createdHost.name;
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
        ? `${initialHost?.paired && !initialHost?.online ? "Reconnect" : "Pair"} ${initialHost?.name ?? "Docker host"}`
        : "Set up Docker host";

  const stepIndex = step === "host" ? 1 : step === "config" ? 2 : 3;

  return (
    <>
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
              {mode === "setup" && !savedHost ? (
                <Button
                  variant="ghost"
                  className="mr-auto"
                  disabled={pending}
                  onClick={() => {
                    setLockedCandidate(null);
                    setCreatedHost(null);
                    configureHost.reset();
                    createRunner.reset();
                    setStep("host");
                  }}
                >
                  <ArrowLeft data-icon="inline-start" /> Back
                </Button>
              ) : null}
              <Button variant="secondary" disabled={pending} onClick={onClose}>
                Cancel
              </Button>
              <Button type="submit" form={formId} disabled={pending || lockedCandidateMissing}>
                {pending ? "Saving…" : mode === "edit" ? "Save & verify" : "Save & continue to pairing"}
              </Button>
            </>
          ) : (
            <>
              <Button variant="secondary" onClick={onClose}>
                Done
              </Button>
              {isOnline && activeCheck?.ready ? (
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
                A dedicated Linux machine runs rootless Docker to create fresh, ephemeral containers for
                Tasks.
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
                  {pairedMachines.length === 1 ? "machine is" : "machines are"} excluded. Dex never converts
                  an ordinary machine into a Docker host automatically.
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
              {lockedCandidateMissing && lockedCandidate ? (
                <div
                  role="alert"
                  className="space-y-2 rounded-dex-row border border-border bg-orange-tint p-3 text-sm"
                >
                  <p className="font-medium text-foreground">Selected host is no longer available</p>
                  <p className="text-xs text-muted-foreground">
                    {lockedCandidate.name} is no longer an unpaired Docker host candidate (it may have been
                    paired or configured in another window). Go back and choose another host.
                  </p>
                </div>
              ) : null}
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
                    status={activeCheck?.ready ? "done" : "needs_attention"}
                    label={
                      classifyDockerHostStatus({ online: isOnline, paired: isPaired }, activeCheck).label
                    }
                    tone={classifyDockerHostStatus({ online: isOnline, paired: isPaired }, activeCheck).tone}
                  />
                </div>
                <ul className="space-y-1.5 text-xs">
                  <StageItem state="done" label="Saved and reserved as Docker management host" />
                  <StageItem
                    state={isOnline ? "done" : "pending"}
                    label={
                      isOnline
                        ? "Connected online to Dex"
                        : isPaired
                          ? "Host is already paired but currently offline"
                          : "Waiting for host to pair and come online"
                    }
                  />
                  <StageItem
                    state={
                      !isOnline
                        ? "idle"
                        : checkingActiveHost
                          ? "pending"
                          : activeCheck?.ready
                            ? "done"
                            : activeCheck || activeCheckError
                              ? "error"
                              : "idle"
                    }
                    label={
                      !isOnline
                        ? "Host checks (Linux agent, rootless Docker, pinned image — run once online)"
                        : checkingActiveHost
                          ? "Checking Linux dex-agent, rootless Docker, and pinned image…"
                          : activeCheck?.ready
                            ? "Host checks passed (Linux agent, rootless Docker, and pinned image verified)"
                            : activeCheck
                              ? activeCheck.message
                              : activeCheckError
                                ? "Host check failed"
                                : "Run host checks"
                    }
                  />
                </ul>
                {isOnline && activeCheck?.ready ? (
                  <p className="text-xs text-muted-foreground">
                    Host checks only verify this Linux host. Creating a Task does not test {activeOrigin} yet;
                    when multiple online hosts exist, starting delivery picks the least-loaded host, so
                    confirm the assigned host after the Task starts.
                  </p>
                ) : null}
              </div>

              {isOnline && activeCheck ? (
                <div className="space-y-2 rounded-dex-row border border-border p-3">
                  <p className="text-xs font-medium text-muted-foreground">Host verification</p>
                  <ul className="space-y-1 text-xs">
                    <StageItem
                      state={activeCheck.linuxAgent ? "done" : "error"}
                      label="Current Linux dex-agent"
                    />
                    <StageItem
                      state={
                        activeCheck.linuxAgent ? (activeCheck.rootlessDocker ? "done" : "error") : "idle"
                      }
                      label="Dedicated rootless Docker daemon"
                    />
                    <StageItem
                      state={
                        activeCheck.linuxAgent && activeCheck.rootlessDocker
                          ? activeCheck.imagePresent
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
                      disabled={checkingActiveHost}
                      onClick={() => onRunCheck(activeHostId)}
                    >
                      {checkingActiveHost ? <Spinner /> : <RefreshCw data-icon="inline-start" />}
                      Re-check
                    </Button>
                    {!activeCheck.ready ? (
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

              {activeCheckError ? (
                <Failure
                  title="Could not verify Docker host"
                  error={activeCheckError}
                  retry={() => onRunCheck(activeHostId)}
                />
              ) : null}

              {!isOnline ? (
                isPaired ? (
                  <div className="space-y-2 rounded-dex-row border border-border bg-card p-3 text-xs text-muted-foreground">
                    <p className="text-sm font-medium text-foreground">Reconnect this paired Docker host</p>
                    <p>
                      This host already has a pairing credential, so Dex cannot issue a new pairing code
                      without revoking it first.
                    </p>
                    <p>
                      On the dedicated Linux host, check and restart the <Mono>dex-agent</Mono> user service
                      (for example <Mono>systemctl --user status dex-agent</Mono> and{" "}
                      <Mono>systemctl --user restart dex-agent</Mono>) and confirm HTTPS access to{" "}
                      <Mono>{activeOrigin}</Mono>.
                    </p>
                    <p className="flex items-center gap-2 pt-1">
                      <Spinner /> Waiting for {activeHostName} to reconnect. Host checks will run again
                      automatically once it comes online.
                    </p>
                    <div className="border-t border-border pt-2">
                      <p className="mb-2">
                        Lost the local credential on this host? Revoke the current credential only if you will
                        re-pair the same Linux host with the same rootless Docker daemon and data store.
                      </p>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => {
                          revokeHost.reset();
                          setConfirmRevoke(true);
                        }}
                      >
                        Revoke credential to re-pair
                      </Button>
                    </div>
                  </div>
                ) : (
                  <div className="space-y-2">
                    {revokedInDialog ? (
                      <p className="text-xs text-muted-foreground">
                        Credential revoked. Request a new pairing command below when you are ready to re-pair
                        on the same dedicated Linux host and rootless Docker daemon.
                      </p>
                    ) : null}
                    <RunnerInstall
                      runnerId={activeHostId}
                      origin={activeOrigin}
                      dedicatedDocker
                      autoIssue={!revokedInDialog}
                    />
                    <p className="flex items-center gap-2 text-xs text-muted-foreground">
                      <Spinner /> Waiting for {activeHostName} to connect. You can close this dialog and
                      resume pairing later from Docker Hosts.
                    </p>
                  </div>
                )
              ) : null}
            </div>
          ) : null}
        </div>
      </AdaptiveOverlay>
      {confirmRevoke && activeHostId ? (
        <Confirm
          title={`Revoke credential for ${activeHostName}?`}
          description="This invalidates the current credential so you can pair again. Only re-pair on the same dedicated Linux host with the same rootless Docker daemon and data store. If you are replacing the daemon or moving to another host, destroy its managed Docker instances first. Dex will not issue a new pairing code until you request one."
          confirmLabel="Revoke credential"
          pending={revokeHost.isPending}
          error={revokeHost.error}
          onCancel={() => {
            revokeHost.reset();
            setConfirmRevoke(false);
          }}
          onConfirm={() => revokeHost.mutate({ path: { runnerId: activeHostId } })}
        />
      ) : null}
    </>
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
