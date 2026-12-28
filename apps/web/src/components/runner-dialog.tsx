import { useId, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { ArrowLeft, Box, ChevronRight, Laptop, SquareTerminal } from "lucide-react";
import type {
  Bot,
  Runner,
  RunnerInput,
  RunnerKind,
  RunnerTestResult,
  SshHostEntry,
} from "../api/generated/types.gen";
import {
  forgetRunnerHostKeyMutation,
  probeRunnerMutation,
  revokeRunnerMutation,
  updateRunnerMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { createRunner } from "../api/generated/sdk.gen";
import { useApp } from "../lib/app-state";
import { refreshRunners } from "../lib/queries";
import {
  tailcatPath,
  runnerAttention,
  slugifyRunnerId,
  validateRunnerId,
  validateRunnerName,
} from "../lib/runners";
import { BotAvatarStack } from "./bot-avatar";
import { Confirm } from "./confirm";
import { SettingsDrawer } from "./dialog";
import { Failure, Spinner } from "./feedback";
import { Field, RadioSegments } from "./form";
import { ProbeResultPanel } from "./probe-result-panel";
import { RunnerDesktop } from "./runner-desktop";
import { RunnerInstall } from "./runner-install";
import { SandboxRunnerFields, useSandboxRunnerForm } from "./runner-sandbox-fields";
import { SshRunnerFields, useSshRunnerForm } from "./runner-ssh-fields";
import { SshConfigHosts } from "./runner-ssh-import";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { StatusBadge } from "./ui/status-badge";
import { Textarea } from "./ui/textarea";

export const runnerChoices = {
  runner: {
    title: "Connect a Machine",
    hint: "Linux or macOS · Outbound pairing",
    icon: Laptop,
  },
  ssh: { title: "SSH Host", hint: "Host or ~/.ssh/config", icon: SquareTerminal },
  e2b: { title: "Sandbox", hint: "E2B Cloud, Local Docker / VM, or a custom gateway", icon: Box },
} satisfies Record<RunnerKind, { title: string; hint: string; icon: typeof Laptop }>;

export function RunnerDialog({
  existing,
  dockerManagement,
  initialKind,
  initialAction,
  runners,
  serverVersion,
  users,
  sshHosts,
  importHosts,
  identityFiles,
  savedTest,
  testing,
  testError,
  onTest,
  onClearTest,
  onRemove,
  onClose,
}: {
  existing?: Runner;
  dockerManagement?: boolean;
  initialKind: RunnerKind | null;
  initialAction?: "desktop" | "install";
  runners: readonly Runner[];
  serverVersion?: string;
  users: readonly Bot[];
  sshHosts: SshHostEntry[];
  importHosts: readonly SshHostEntry[];
  identityFiles: string[];
  savedTest?: RunnerTestResult;
  testing?: boolean;
  testError: unknown;
  onTest: (id: string) => void;
  onClearTest: (id: string) => void;
  onRemove: () => void;
  onClose: () => void;
}) {
  const { notify } = useApp();
  const [kind, setKind] = useState<RunnerKind | null>(existing?.kind ?? initialKind);
  const [action, setAction] = useState(initialAction);
  const [confirmRevoke, setConfirmRevoke] = useState(false);
  const [tried, setTried] = useState(false);
  const [runnerId, setRunnerId] = useState("");

  const [transport, setTransport] = useState<"https" | "tailcat">(
    existing?.config.transport === "tailcat" ? "tailcat" : "https",
  );

  const tailcat = transport === "tailcat";
  const [serviceName, setServiceName] = useState(existing?.kind === "runner" ? existing.name : "");
  const [desc, setDesc] = useState(existing?.desc ?? "");
  const [draftTest, setDraftTest] = useState<RunnerTestResult | null>(null);
  const [paired, setPaired] = useState<Pick<Runner, "id" | "name"> | null>(null);
  const descTooLong = Array.from(desc).length > 500;
  const serviceNameError = validateRunnerName(serviceName);
  const idError = existing ? undefined : validateRunnerId(runnerId);

  function resetProbe() {
    setDraftTest(null);
  }

  const ssh = useSshRunnerForm(existing?.kind === "ssh" ? existing : undefined, sshHosts, resetProbe);
  const sandbox = useSandboxRunnerForm(existing?.kind === "e2b" ? existing : undefined, resetProbe);

  const create = useMutation({
    mutationFn: async ({ body }: { body: RunnerInput; pair?: boolean }) => {
      const result = await createRunner({ body, throwOnError: true });

      return result.data;
    },
    onSuccess: async (saved, { pair }) => {
      if (pair) setPaired(saved);
      await refreshRunners();

      if (pair) return;

      onClose();
      notify(`Added ${saved.name}.`);
    },
  });

  const update = useMutation({
    ...updateRunnerMutation(),
    onSuccess: async (saved) => {
      onClearTest(saved.id);
      await refreshRunners();
      onClose();
      notify(`Updated ${saved.name}.`);
    },
  });

  const probe = useMutation({
    ...probeRunnerMutation(),
    onSuccess: setDraftTest,
  });

  const forgetHostKey = useMutation({
    ...forgetRunnerHostKeyMutation(),
    onSuccess: () => {
      if (!existing) return;

      onClearTest(existing.id);
      resetProbe();

      if (draftTest) probe.mutate({ body: ssh.probeBody(existing.id) });
      else onTest(existing.id);
    },
  });

  const revoke = useMutation({
    ...revokeRunnerMutation(),
    onSuccess: async () => {
      await refreshRunners();
      setConfirmRevoke(false);
      notify(`Revoked ${existing?.name}.`);
    },
  });

  const pending = create.isPending || update.isPending;
  const active = kind === "ssh" ? ssh : sandbox;
  const currentName = kind === "runner" ? serviceName : active.viewProps.name;
  const result = draftTest ?? savedTest;
  const testPending = testing || probe.isPending || forgetHostKey.isPending;
  const liveMachine = paired ? runners.find((env) => env.id === paired.id)?.runner : existing?.runner;
  const attention = existing ? runnerAttention(existing, serverVersion, result) : undefined;

  function runProbe() {
    setTried(true);

    if (pending || testPending) return;

    if (kind === "runner" && existing) {
      onTest(existing.id);
    } else if (kind !== "runner" && !active.hasConfigErrors) {
      probe.mutate({ body: active.probeBody(existing?.id) });
    }
  }

  function submit(pair = true) {
    setTried(true);

    if (!kind || paired || pending || testPending || descTooLong || idError) return;

    if (kind === "runner" ? serviceNameError : active.hasErrors) return;

    const fields =
      kind === "runner"
        ? { name: serviceName.trim(), kind, config: tailcat ? { transport } : {} }
        : active.submitBody();

    const body: RunnerInput = { ...fields, desc };

    if (existing) update.mutate({ path: { runnerId: existing.id }, body });
    else
      create.mutate({
        body: runnerId.trim() ? { ...body, id: runnerId.trim() } : body,
        pair: kind === "runner" && pair,
      });
  }

  function choose(next: RunnerKind | null) {
    setKind(next);
    setTried(false);
    resetProbe();
    probe.reset();
    create.reset();
  }

  const optionalFields = (
    <>
      <Field
        label="ID"
        hint={existing ? "Fixed after creation." : "Generated if blank. Fixed after creation."}
        error={runnerId.trim() || tried ? idError : undefined}
      >
        {(ids) => (
          <Input
            {...ids}
            className="font-mono"
            maxLength={32}
            spellCheck={false}
            placeholder={slugifyRunnerId(currentName) || "Automatic"}
            value={existing?.id ?? runnerId}
            disabled={Boolean(existing) || pending}
            onChange={(event) => setRunnerId(event.target.value)}
          />
        )}
      </Field>
      <Field
        label="Description"
        hint="Optional"
        error={descTooLong ? "Use 500 characters or fewer." : undefined}
      >
        {(ids) => (
          <Textarea
            {...ids}
            value={desc}
            disabled={pending}
            onChange={(event) => setDesc(event.target.value)}
          />
        )}
      </Field>
    </>
  );

  const warningId = useId();

  const sandboxWarning =
    kind === "e2b" ? (
      <p id={warningId} className="w-full text-sm text-orange">
        Testing creates a temporary Sandbox and may incur charges.
      </p>
    ) : null;

  const testButton = (
    <Button
      variant="outline"
      size={existing ? "sm" : "default"}
      className={existing ? undefined : "mr-auto"}
      aria-describedby={sandboxWarning ? warningId : undefined}
      disabled={pending || testPending}
      onClick={runProbe}
    >
      {testPending ? <Spinner /> : null}
      {testPending ? "Testing…" : "Test connection"}
    </Button>
  );

  const title = existing ? `Edit ${existing.name}` : kind ? runnerChoices[kind].title : "Add Runner";

  return (
    <SettingsDrawer
      title={title}
      pending={pending}
      onClose={onClose}
      footer={
        paired || action ? (
          <Button onClick={action ? () => setAction(undefined) : onClose} disabled={pending}>
            Done
          </Button>
        ) : kind ? (
          <>
            {existing ? (
              <Button
                variant="ghost"
                className="mr-auto text-red"
                aria-label={`Remove ${existing.name}`}
                disabled={pending}
                onClick={onRemove}
              >
                Remove
              </Button>
            ) : null}
            {!existing ? sandboxWarning : null}
            {kind !== "runner" && !existing ? testButton : null}
            {dockerManagement && !existing && kind === "runner" && !tailcat ? (
              <Button variant="outline" className="min-h-11" onClick={() => submit(false)} disabled={pending}>
                Save without pairing
              </Button>
            ) : null}
            <Button onClick={() => submit()} disabled={pending || testPending}>
              {pending
                ? "Saving…"
                : existing
                  ? "Save changes"
                  : kind === "runner"
                    ? "Get install command"
                    : "Add Runner"}
            </Button>
          </>
        ) : null
      }
    >
      {paired ? (
        <div className="flex flex-col gap-3" aria-live="polite">
          <p className="text-sm font-medium">
            {paired.name}
            {tailcat ? " · Tailcat" : " · HTTPS"}
          </p>
          {liveMachine?.online ? (
            <StatusBadge
              status="done"
              label={[
                "Machine connected",
                tailcat ? tailcatPath(liveMachine) : null,
                liveMachine.os,
                liveMachine.arch,
                liveMachine.version,
              ]
                .filter(Boolean)
                .join(" · ")}
              className="h-auto self-start whitespace-normal"
            />
          ) : (
            <>
              <RunnerInstall tailcat={tailcat} runnerId={paired.id} autoIssue />
              <p className="flex items-center gap-2 text-sm text-muted-foreground">
                <Spinner /> Waiting for the machine to connect
              </p>
            </>
          )}
        </div>
      ) : action === "desktop" && existing ? (
        <RunnerDesktop
          runnerId={existing.id}
          runnerName={existing.name}
          online={Boolean(liveMachine?.online)}
          autoOpen
        />
      ) : action === "install" && existing ? (
        <RunnerInstall tailcat={tailcat} runnerId={existing.id} />
      ) : !kind ? (
        <section aria-label="Quick Connect" className="grid gap-2">
          <h3 className="text-sm font-medium">Quick Connect</h3>
          {(["runner", "ssh", "e2b"] as const).map((key) => {
            const { title: label, hint, icon: Icon } = runnerChoices[key];

            return (
              <Button
                key={key}
                variant="outline"
                className="h-auto min-h-13 w-full justify-start gap-3 rounded-lg px-3 py-2 text-left whitespace-normal"
                onClick={() => choose(key)}
              >
                <Icon aria-hidden />
                <span className="min-w-0 flex-1">
                  <span className="block">{label}</span>
                  <span className="block text-xs font-normal text-muted-foreground">{hint}</span>
                </span>
                <ChevronRight className="size-4 text-muted-foreground" aria-hidden />
              </Button>
            );
          })}
        </section>
      ) : (
        <>
          {!existing ? (
            <Button
              variant="ghost"
              size="sm"
              className="self-start"
              disabled={pending || testPending}
              onClick={() => choose(null)}
            >
              <ArrowLeft data-icon="inline-start" /> All Runner types
            </Button>
          ) : (
            <div className="flex flex-col gap-3 rounded-lg border border-border p-3">
              {kind === "runner" || attention ? (
                <div className="flex flex-wrap items-center gap-2">
                  <StatusBadge
                    size="sm"
                    status={attention ? "needs_attention" : "done"}
                    label={attention?.label ?? "Online"}
                    tone={attention?.tone}
                  />
                  {liveMachine ? (
                    <span className="text-xs text-muted-foreground">
                      {[
                        liveMachine.os,
                        liveMachine.arch,
                        liveMachine.version,
                        tailcat ? "Tailcat · Experimental" : "HTTPS",
                        tailcat ? tailcatPath(liveMachine) : null,
                      ]
                        .filter(Boolean)
                        .join(" · ")}
                    </span>
                  ) : null}
                  <BotAvatarStack bots={users} />
                </div>
              ) : null}
              {kind === "runner" && tailcat && liveMachine?.online && liveMachine.path === "derp" ? (
                <p className="text-sm text-muted-foreground">
                  Traffic is encrypted. The relay can limit transfer speed. No action is required.
                </p>
              ) : null}
              {kind === "runner" && tailcat && !liveMachine?.online ? (
                <p className="text-sm text-muted-foreground">
                  Dex cannot reach the agent. Check dex-agent and relay access on both machines. Dex never
                  switches to HTTPS.
                </p>
              ) : null}
              <div className="flex flex-wrap items-center gap-2">
                {kind === "runner" ? (
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={!liveMachine?.online}
                    onClick={() => setAction("desktop")}
                  >
                    Desktop
                  </Button>
                ) : null}
                {sandboxWarning}
                {testButton}
                {kind === "runner" ? (
                  <>
                    <Button size="sm" variant="outline" onClick={() => setAction("install")}>
                      Install cmd
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setConfirmRevoke(true)}>
                      Revoke machine
                    </Button>
                  </>
                ) : null}
                {kind !== "runner" && !attention ? <BotAvatarStack bots={users} /> : null}
              </div>
            </div>
          )}

          {!existing && kind === "ssh" ? (
            <SshConfigHosts
              hosts={importHosts}
              pending={pending || testPending}
              pendingAlias={create.isPending ? create.variables.body.config?.host : undefined}
              onImport={(alias) =>
                create.mutate({ body: { name: alias, kind: "ssh", config: { host: alias } } })
              }
            />
          ) : null}

          {probe.error || testError || forgetHostKey.error ? (
            <Failure title="Connection test failed" error={probe.error ?? testError ?? forgetHostKey.error} />
          ) : null}
          {result ? (
            <ProbeResultPanel
              probe={result}
              forgetting={testPending}
              onForgetHostKey={
                existing && kind === "ssh" && result.hostKeyChanged
                  ? () => forgetHostKey.mutate({ path: { runnerId: existing.id } })
                  : undefined
              }
            />
          ) : null}
          {create.error || update.error ? (
            <Failure title="Could not save Runner" error={create.error ?? update.error} />
          ) : null}

          <form
            className="flex flex-col gap-4"
            noValidate
            onSubmit={(event) => {
              event.preventDefault();
              submit();
            }}
          >
            {kind === "ssh" ? (
              <SshRunnerFields
                controller={ssh}
                sshHosts={sshHosts}
                identityFiles={identityFiles}
                show={(key) => (tried ? ssh.errors[key] : undefined)}
              />
            ) : kind === "e2b" ? (
              <SandboxRunnerFields
                controller={sandbox}
                show={(key) => (tried ? sandbox.errors[key] : undefined)}
              />
            ) : (
              <Field label="Name" error={tried ? serviceNameError : undefined}>
                {(ids) => (
                  <Input
                    {...ids}
                    maxLength={60}
                    value={serviceName}
                    onChange={(event) => setServiceName(event.target.value)}
                  />
                )}
              </Field>
            )}

            {!existing && kind === "runner" ? (
              <div className="space-y-2">
                <RadioSegments
                  label="Connection"
                  value={transport}
                  options={[
                    { label: "HTTPS", value: "https" },
                    { label: "Tailcat · Experimental", value: "tailcat" },
                  ]}
                  onChange={setTransport}
                />
                <p className="text-sm text-muted-foreground">
                  {tailcat
                    ? "Connect automatically without a public IP or VPN."
                    : "Recommended when the machine can reach your Dex HTTPS URL."}
                </p>
                {tailcat ? (
                  <details className="text-sm text-muted-foreground">
                    <summary className="cursor-pointer">Network requirements and limits</summary>
                    Both hosts need outbound access to the same DERP relay for setup. Tailcat tries direct UDP
                    and uses the relay when needed. Public relays can limit speed or withdraw access. They do
                    not guarantee uptime. Dex never switches to HTTPS.
                  </details>
                ) : null}
              </div>
            ) : null}
            {!existing && kind === "runner" ? (
              <details className="space-y-3" open={(tried && Boolean(idError || descTooLong)) || undefined}>
                <summary className="cursor-pointer text-sm font-medium">Advanced settings</summary>
                {optionalFields}
              </details>
            ) : (
              optionalFields
            )}
            <button type="submit" hidden />
          </form>
        </>
      )}

      {existing && confirmRevoke ? (
        <Confirm
          title={`Revoke ${existing.name}?`}
          description="Disconnect this Machine and revoke its access to Dex."
          confirmLabel="Disconnect and revoke"
          pending={revoke.isPending}
          error={revoke.error}
          onCancel={() => {
            revoke.reset();
            setConfirmRevoke(false);
          }}
          onConfirm={() => revoke.mutate({ path: { runnerId: existing.id } })}
        />
      ) : null}
    </SettingsDrawer>
  );
}
