import { useMemo, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import type { LocalCli, ModelConfig, Provider, Settings } from "../api/generated/types.gen";
import {
  getSettingsOptions,
  getSettingsQueryKey,
  listRunnersOptions,
  setProviderMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { errorText, queryClient, refreshSettings } from "../lib/queries";
import { useApp } from "../lib/app-state";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Switch } from "./ui/switch";
import { AdaptiveOverlay } from "./dialog";
import { Failure, Spinner } from "./feedback";
import { Field, Input, RadioSegments, SavedSecret, Select } from "./form";
import { ProviderModels } from "./provider-models";

// The same rule as customID in internal/settings.
const providerId = /^[a-z0-9][a-z0-9-]{0,39}$/;

// Use the same Unicode space and control categories as checkCommand in internal/settings.
function cliCommand(command: string, id: string, kind: string) {
  if (kind === "oar") return command.trim() || "oar";

  return command.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "") || (id === "agy" ? "agy" : "");
}

function commandError(command: string) {
  if (!command) return "Enter a CLI command.";

  if (/[\p{White_Space}\p{Cc}]/u.test(command) || (command.includes("/") && !command.startsWith("/")))
    return "Enter a CLI command name or an absolute executable path without spaces or arguments.";

  return "";
}

const examples = new Map([
  ["openai-completions", "http://127.0.0.1:1234/v1"],
  ["openai-responses", "https://api.openai.com/v1"],
  ["anthropic-messages", "https://api.anthropic.com"],
]);

const notes = new Map([
  ["openai-completions", "Session Completions. Works with local servers such as LM Studio or Ollama."],
  ["openai-responses", "OpenAI Responses API."],
  ["anthropic-messages", "Anthropic Messages API."],
]);

const kinds = [
  { value: "builtin", label: "Built-in service" },
  { value: "custom", label: "Custom endpoint" },
  { value: "acp", label: "Local CLI" },
  { value: "oar", label: "OAR CLI" },
] as const;

const kindHints = {
  builtin: "Anthropic, OpenAI, OpenRouter and others. Needs a key.",
  custom: "An OpenAI- or Anthropic-compatible HTTP endpoint.",
  oar: "OAR runs with Full access on the selected Runner. Dex MCP approvals still apply.",
  acp: "A CLI that supports ACP on the Dex host or an Outbound Machine.",
};

function slug(name: string) {
  return name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-|-$/g, "")
    .slice(0, 40);
}

function sameCli(p: Provider, cli: LocalCli, runnerId: string) {
  const selected = p.runnerId === "local" ? "" : (p.runnerId ?? "");

  return p.api === "acp" && selected === runnerId && (p.command === cli.command || p.command === cli.path);
}

function freeCliId(base: string, machine: string, fresh: Settings) {
  const used = new Set([...fresh.providers, ...fresh.builtins].map((p) => p.id));

  if (!used.has(base)) return base;

  const prefix = `${base}-${slug(machine) || "machine"}`;
  let id = prefix.slice(0, 40);

  for (let n = 2; used.has(id); n++) {
    const suffix = `-${n}`;
    id = `${prefix.slice(0, 40 - suffix.length)}${suffix}`;
  }

  return id;
}

function urlError(raw: string) {
  try {
    const url = new URL(raw);

    if (url.protocol !== "http:" && url.protocol !== "https:") return "Use an http or https URL.";

    if (url.username || url.password)
      return "Remove the user name from the URL. Put the credential in the key.";

    return "";
  } catch {
    return "Enter a full URL, for example http://127.0.0.1:1234/v1.";
  }
}

export function ProviderDialog({
  settings,
  existing: initial,
  onClose,
}: {
  settings: Settings;
  existing?: Provider;
  onClose: () => void;
}) {
  const { notify } = useApp();
  const apis = Object.keys(settings.apis).filter((value) => value !== "acp" && value !== "oar");
  const free = settings.builtins.filter((b) => !settings.providers.some((p) => p.id === b.id));
  // After a save with a listing error, the dialog stays open and edits the saved provider.
  const [savedId, setSavedId] = useState(initial?.id ?? "");
  const existing = settings.providers.find((p) => p.id === savedId) ?? initial;

  const [kind, setKind] = useState<(typeof kinds)[number]["value"]>(
    initial?.api === "acp" || initial?.api === "oar" ? initial.api : initial?.api ? "custom" : "builtin",
  );

  const [builtin, setBuiltin] = useState(initial && !initial.api ? initial.id : (free[0]?.id ?? ""));
  const [name, setName] = useState(initial?.api ? initial.name : "");
  const [id, setId] = useState(initial?.api ? initial.id : "");
  const [idEdited, setIdEdited] = useState(!!initial);

  const [api, setApi] = useState(
    initial?.api && initial.api !== "acp" && initial.api !== "oar" ? initial.api : (apis[0] ?? ""),
  );

  const [url, setUrl] = useState(initial?.baseUrl ?? "");
  const [command, setCommand] = useState(initial?.command ?? "");
  const [args, setArgs] = useState(initial ? (initial.args ?? "") : "acp");
  const [autoApprove, setAutoApprove] = useState(initial?.autoApprove ?? false);
  const [runnerId, setRunnerId] = useState(initial?.runnerId === "local" ? "" : (initial?.runnerId ?? ""));
  const [key, setKey] = useState("");
  const [replace, setReplace] = useState(!initial?.keySet);
  // An empty saved list enables every model that the endpoint lists.
  const [allModels, setAllModels] = useState(!initial?.models.length);
  const [models, setModels] = useState<string[]>(initial?.models ?? []);
  const [modelConfigs, setModelConfigs] = useState<Record<string, ModelConfig>>(initial?.modelConfigs ?? {});
  const [tried, setTried] = useState(false);
  const [listingError, setListingError] = useState("");
  const targetId = kind === "builtin" ? builtin : id;
  const isCli = kind === "acp" || kind === "oar";
  // No change event covers Machine state, so read it fresh each time the form opens.
  const runners = useQuery({ ...listRunnersOptions(), enabled: isCli, staleTime: 0 });
  const machines = runners.data?.runners.filter((runner) => runner.kind === "runner") ?? [];
  const selectedMachine = machines.find((item) => item.id === runnerId);

  const detected = (runnerId ? (selectedMachine?.runner?.acpClis ?? []) : settings.localClis).filter(
    (cli) => cli.detected,
  );

  const [customOpen, setCustomOpen] = useState<boolean | undefined>();
  const showForm = kind !== "acp" || !!existing || (customOpen ?? detected.length === 0);
  const submittedCommand = cliCommand(command, id, kind);
  const invalidRuntime = kind === "oar" && (!args || /^-|[\p{White_Space}\p{Cc}]/u.test(args));
  const cliError = commandError(submittedCommand);

  const save = useMutation({
    ...setProviderMutation(),
    onSuccess: async (result) => {
      setKey("");
      setReplace(false);
      setSavedId(result.id);
      await refreshSettings();

      if (result.error) setListingError(result.error);
      else {
        onClose();
        notify(
          result.modelCount === undefined
            ? `Saved ${result.name}.`
            : `Saved ${result.name}. ${result.modelCount} models are available.`,
        );
      }
    },
    onError: async (_, variables) => {
      // The save can fail after the provider was stored, so read the settings again. The typed key
      // is dropped; enter it again to retry.
      setKey("");
      await refreshSettings();
      const fresh = queryClient.getQueryData<Settings>(getSettingsQueryKey());

      if (fresh?.providers.some((p) => p.id === variables.path.providerId))
        setSavedId(variables.path.providerId);
    },
  });

  const errors: Partial<Record<"id" | "name" | "url" | "key" | "command" | "args" | "models", string>> = {};

  if (kind === "builtin") {
    if (!builtin) errors.id = "Every built-in provider is already added.";

    if (!existing?.keySet && !key.trim()) errors.key = "A built-in provider needs an API key.";
  } else {
    if (!existing) {
      if (!providerId.test(id))
        errors.id = "Use 1 to 40 lowercase letters, digits, or hyphens. Start with a letter or digit.";
      else if (settings.builtins.some((b) => b.id === id))
        errors.id = `${id} is a built-in provider; choose another ID.`;
      else if (settings.providers.some((p) => p.id === id))
        errors.id = `A provider with the ID ${id} already exists.`;
    }

    if (!name.trim()) errors.name = "Enter a name.";

    if (isCli) {
      if (cliError) errors.command = cliError;

      if (invalidRuntime) errors.args = "Enter one runtime name without spaces or a leading dash.";
    } else {
      const problem = urlError(url.trim());

      if (problem) errors.url = problem;
    }

    if (!allModels && !models.length) errors.models = "Choose at least one model, or enable all models.";

    if (!isCli && !errors.models) {
      for (const [modelId, cfg] of Object.entries(modelConfigs)) {
        if (!allModels && !models.includes(modelId)) continue;

        if (
          !Number.isInteger(cfg.contextWindow) ||
          cfg.contextWindow < 1 ||
          cfg.contextWindow > 2147483647 ||
          !Number.isInteger(cfg.maxOutputTokens) ||
          cfg.maxOutputTokens < 1 ||
          cfg.maxOutputTokens > 2147483647
        ) {
          errors.models = `Model ${modelId} needs positive whole token limits.`;
          break;
        }

        if (cfg.maxOutputTokens > cfg.contextWindow) {
          errors.models = `Model ${modelId} max output tokens cannot exceed its context window.`;
          break;
        }
      }
    }
  }

  const valid = Object.keys(errors).length === 0;
  const show = (field: keyof typeof errors) => (tried ? errors[field] : undefined);

  const listInput = useMemo(() => {
    if (kind === "builtin") return null;

    if (kind === "acp" || kind === "oar") {
      const executable = cliCommand(command, id, kind);

      return commandError(executable) || invalidRuntime
        ? null
        : { api: kind, command: executable, args: args.trim(), runnerId };
    }

    return urlError(url.trim())
      ? null
      : { providerId: existing?.id, api, baseUrl: url.trim(), apiKey: key.trim() || undefined };
  }, [kind, existing?.id, api, url, key, command, id, invalidRuntime, args, runnerId]);

  const builtinName = settings.builtins.find((b) => b.id === builtin)?.name ?? builtin;

  const addDetected = useMutation({
    mutationFn: async (cli: LocalCli) => {
      const fresh = await queryClient.fetchQuery({ ...getSettingsOptions(), staleTime: 0 });

      if (fresh.providers.some((p) => sameCli(p, cli, runnerId))) return;

      const machine = selectedMachine?.name;
      const detectedName = machine ? `${cli.name} · ${machine}` : cli.name;
      const detectedId = freeCliId(cli.id, machine ?? "local", fresh);
      const detectedArgs = fresh.localClis.find((preset) => preset.id === cli.id)?.args ?? "";

      // Keep the saved provider editable if model listing fails.
      setName(detectedName);
      setId(detectedId);
      setCommand(cli.command);
      setArgs(detectedArgs);
      setAutoApprove(false);
      setIdEdited(true);
      setAllModels(true);
      setModels([]);
      setModelConfigs({});
      setTried(false);
      setListingError("");
      save.mutate({
        path: { providerId: detectedId },
        body: {
          name: detectedName,
          api: "acp",
          command: cli.command,
          args: detectedArgs,
          runnerId,
          models: [],
        },
      });
    },
    onError: (error) => notify(`Could not load providers. ${errorText(error)}`),
  });

  function submit() {
    setTried(true);
    setListingError("");

    if (!showForm || !valid || save.isPending || addDetected.isPending) return;

    const activeConfigs: Record<string, ModelConfig> = {};

    if (!isCli && kind === "custom") {
      for (const [modelId, cfg] of Object.entries(modelConfigs)) {
        if (allModels || models.includes(modelId)) activeConfigs[modelId] = cfg;
      }
    }

    const customBody = {
      api,
      baseUrl: url.trim(),
      apiKey: key.trim(),
      modelConfigs: Object.keys(activeConfigs).length ? activeConfigs : undefined,
    };

    save.mutate({
      path: { providerId: targetId },
      body:
        kind === "builtin"
          ? { api: "", apiKey: key.trim() }
          : {
              name: name.trim(),
              ...(isCli
                ? {
                    api: kind,
                    command: submittedCommand,
                    args: args.trim(),
                    autoApprove: kind === "acp" && autoApprove,
                    runnerId,
                  }
                : customBody),
              models: allModels ? [] : models,
            },
    });
  }

  const failure = save.error ? errorText(save.error) : "";

  return (
    <AdaptiveOverlay
      title={existing ? `Edit ${existing.name}` : "Add provider"}
      description={existing ? `Provider ID ${existing.id} is fixed.` : undefined}
      pending={save.isPending}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" onClick={onClose} disabled={save.isPending}>
            {listingError ? "Close" : "Cancel"}
          </Button>
          {showForm ? (
            <Button onClick={submit} disabled={save.isPending}>
              {save.isPending ? (
                <Spinner className="border-primary-foreground/30 border-t-primary-foreground" />
              ) : null}
              {save.isPending ? "Saving and listing models…" : existing ? "Save changes" : "Save provider"}
            </Button>
          ) : null}
        </>
      }
    >
      <form
        className="flex flex-col gap-4"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          submit();
        }}
      >
        {!existing ? (
          <div className="flex flex-col gap-1.5">
            <RadioSegments
              className="max-sm:[&>div]:grid max-sm:[&>div]:h-auto max-sm:[&>div]:grid-cols-2 max-sm:[&>div]:rounded-xl"
              label="Type"
              options={kinds}
              value={kind}
              onChange={(value) => {
                if (save.isPending) return;

                if (value !== kind && (value === "oar" || kind === "oar")) {
                  setCommand(value === "oar" ? "oar" : "");
                  setArgs(value === "oar" ? "" : "acp");
                }

                setKind(value);
                setKey("");
                setAllModels(true);
                setModels([]);
                setModelConfigs({});
                setTried(false);
              }}
            />
            <p className="text-xs text-muted-foreground">{kindHints[kind]}</p>
          </div>
        ) : null}

        {isCli ? (
          <Field
            label="Runner"
            hint={
              existing
                ? "Add a new provider to use another Runner."
                : "Dex lists models and runs the CLI here."
            }
          >
            {({ id: field, describedBy }) => (
              <Select
                id={field}
                aria-describedby={describedBy}
                value={runnerId}
                disabled={!!existing || save.isPending || addDetected.isPending}
                onChange={(e) => {
                  setRunnerId(e.target.value);
                  setCustomOpen(undefined);
                }}
              >
                <option value="">Local</option>
                {machines.map((machine) => (
                  <option key={machine.id} value={machine.id}>
                    {machine.name}
                    {machine.runner ? (machine.runner.online ? " (Online)" : " (Offline)") : ""}
                  </option>
                ))}
              </Select>
            )}
          </Field>
        ) : null}

        {kind === "acp" && !existing ? (
          <div className="flex flex-col items-start gap-2">
            {detected.length ? (
              <>
                <h3 className="text-sm font-medium">Detected on {selectedMachine?.name ?? "this host"}</h3>
                <ul
                  aria-label="Detected CLIs"
                  className="w-full divide-y divide-border rounded-md border border-border"
                >
                  {detected.map((cli) => {
                    const added = settings.providers.some((p) => sameCli(p, cli, runnerId));
                    const label = added ? "Added" : "Add";

                    const adding =
                      (addDetected.isPending || save.isPending) && addDetected.variables?.id === cli.id;

                    return (
                      <li key={cli.id} className="flex items-center gap-3 px-3 py-2">
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-sm font-medium">{cli.name}</span>
                            <Badge variant="secondary">Detected</Badge>
                          </div>
                          <p className="break-all font-mono text-xs text-muted-foreground">
                            {cli.path ? `${cli.command} · ${cli.path}` : cli.command}
                          </p>
                        </div>
                        <Button
                          type="button"
                          variant="secondary"
                          size="xs"
                          aria-label={`${label} ${cli.name}`}
                          disabled={added || save.isPending || addDetected.isPending}
                          onClick={() => addDetected.mutate(cli)}
                        >
                          {adding ? <Spinner /> : null}
                          {adding ? "Adding…" : label}
                        </Button>
                      </li>
                    );
                  })}
                </ul>
              </>
            ) : (
              <p className="text-xs text-muted-foreground">
                {runnerId
                  ? "This Machine reported no ACP CLIs."
                  : "No known ACP CLIs found on the host PATH."}{" "}
                You can add a custom CLI below.
              </p>
            )}
            <Button
              type="button"
              variant="ghost"
              size="sm"
              aria-expanded={showForm}
              disabled={save.isPending}
              onClick={() => setCustomOpen(!showForm)}
            >
              {showForm ? "Hide custom CLI" : "Add custom CLI"}
            </Button>
          </div>
        ) : null}

        {kind === "builtin" ? (
          existing ? (
            <p className="text-xs text-muted-foreground">
              <span className="font-medium text-foreground">{builtinName}</span> is built in. Only the key can
              change.
            </p>
          ) : (
            <Field label="Service" error={show("id")}>
              {({ id: field, describedBy, invalid }) => (
                <Select
                  id={field}
                  aria-describedby={describedBy}
                  aria-invalid={invalid}
                  value={builtin}
                  disabled={!free.length}
                  onChange={(e) => setBuiltin(e.target.value)}
                >
                  {free.map((b) => (
                    <option key={b.id} value={b.id}>
                      {b.name}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          )
        ) : showForm ? (
          <>
            <div className={existing ? "flex flex-col" : "grid gap-4 sm:grid-cols-2"}>
              <Field label="Name" error={show("name")}>
                {({ id: field, describedBy, invalid }) => (
                  <Input
                    id={field}
                    aria-describedby={describedBy}
                    aria-invalid={invalid}
                    value={name}
                    placeholder={kind === "oar" ? "OAR" : isCli ? "Antigravity" : "LM Studio"}
                    onChange={(e) => {
                      setName(e.target.value);

                      if (!idEdited) setId(slug(e.target.value));
                    }}
                  />
                )}
              </Field>
              {existing ? null : (
                <Field label="Provider ID" hint="The model prefix. Fixed after save." error={show("id")}>
                  {({ id: field, describedBy, invalid }) => (
                    <Input
                      id={field}
                      aria-describedby={describedBy}
                      aria-invalid={invalid}
                      className="font-mono"
                      value={id}
                      maxLength={40}
                      onChange={(e) => {
                        setIdEdited(true);
                        setId(e.target.value);
                      }}
                    />
                  )}
                </Field>
              )}
            </div>
            {isCli ? (
              <>
                <Field
                  label="CLI command"
                  hint="Use an executable on each Runner's PATH or the same absolute path on each Runner. The CLI uses the Runner account's permissions and login."
                  error={show("command")}
                >
                  {({ id: field, describedBy, invalid }) => (
                    <Input
                      id={field}
                      aria-describedby={describedBy}
                      aria-invalid={invalid}
                      className="font-mono"
                      placeholder={kind === "oar" ? "oar" : "agy"}
                      spellCheck={false}
                      value={command}
                      onChange={(e) => setCommand(e.target.value)}
                    />
                  )}
                </Field>
                <Field
                  label={kind === "oar" ? "Runtime" : "Arguments"}
                  error={show("args")}
                  hint={
                    kind === "oar"
                      ? "Enter one runtime, such as codex or pi. Native tools have Full access without confirmation."
                      : "Optional. Separate arguments with spaces. Do not use quotes. Leave empty for no arguments."
                  }
                >
                  {({ id: field, describedBy, invalid }) => (
                    <Input
                      aria-invalid={invalid}
                      id={field}
                      aria-describedby={describedBy}
                      className="font-mono"
                      spellCheck={false}
                      value={args}
                      disabled={kind === "oar" && !!existing}
                      onChange={(e) => setArgs(e.target.value)}
                    />
                  )}
                </Field>
                {kind === "acp" ? (
                  <Field
                    label="Auto-approve CLI permissions"
                    hint="When on, the CLI can run commands and edit files on the Runner without asking. This is outside Dex approvals."
                  >
                    {({ id: field, describedBy }) => (
                      <Switch
                        id={field}
                        aria-describedby={describedBy}
                        checked={autoApprove}
                        onCheckedChange={setAutoApprove}
                        disabled={save.isPending}
                      />
                    )}
                  </Field>
                ) : null}
              </>
            ) : (
              <>
                <Field label="API" hint={existing ? undefined : notes.get(api)}>
                  {({ id: field, describedBy }) => (
                    <Select
                      id={field}
                      aria-describedby={describedBy}
                      value={api}
                      onChange={(e) => setApi(e.target.value)}
                    >
                      {apis.map((value) => (
                        <option key={value} value={value}>
                          {settings.apis[value]}
                        </option>
                      ))}
                    </Select>
                  )}
                </Field>
                <Field label="Base URL" error={show("url")}>
                  {({ id: field, describedBy, invalid }) => (
                    <Input
                      id={field}
                      type="url"
                      aria-describedby={describedBy}
                      aria-invalid={invalid}
                      className="font-mono"
                      placeholder={examples.get(api)}
                      value={url}
                      onChange={(e) => setUrl(e.target.value)}
                    />
                  )}
                </Field>
              </>
            )}
          </>
        ) : null}

        {isCli ? null : existing?.keySet && !replace ? (
          <SavedSecret
            label="API key"
            text="Saved key ••••"
            hint="dex never shows a saved key."
            action="Replace key"
            onReplace={() => setReplace(true)}
          />
        ) : (
          <Field
            label="API key"
            hint={
              kind === "builtin" && !existing?.keySet
                ? "dex stores the key on this computer and never shows it again."
                : undefined
            }
            error={show("key")}
          >
            {({ id: field, describedBy, invalid }) => (
              <Input
                id={field}
                type="password"
                autoComplete="new-password"
                spellCheck={false}
                aria-describedby={describedBy}
                aria-invalid={invalid}
                className="font-mono"
                placeholder={
                  existing?.keySet ? "Empty keeps the saved key" : kind === "custom" ? "Optional" : undefined
                }
                value={key}
                onChange={(e) => setKey(e.target.value)}
              />
            )}
          </Field>
        )}

        {kind !== "builtin" && showForm ? (
          <ProviderModels
            key={kind}
            input={listInput}
            isAcp={isCli}
            all={allModels}
            onAllChange={setAllModels}
            selected={models}
            onSelectedChange={setModels}
            configs={modelConfigs}
            onConfigsChange={setModelConfigs}
            error={show("models")}
          />
        ) : null}
        <button type="submit" hidden />
      </form>
      {listingError ? (
        <Failure title="Saved. Model listing failed.">
          <p className="font-mono text-xs">{listingError}</p>
          <p className="mt-1">
            The provider stays saved.{" "}
            {isCli ? "Check the CLI command and login" : "Check the base URL and the key"}, or add model IDs.
          </p>
        </Failure>
      ) : null}
      {failure ? (
        <Failure
          title={failure.startsWith("saved,") ? "Saved, but not applied" : "Provider not saved"}
          error={save.variables?.body.apiKey ? `${failure} Enter the API key again to retry.` : failure}
        />
      ) : null}
    </AdaptiveOverlay>
  );
}
