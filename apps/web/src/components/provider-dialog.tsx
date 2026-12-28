import { useMemo, useState } from "react";
import { ArrowLeft, ChevronDown } from "lucide-react";
import { useMutation, useQuery } from "@tanstack/react-query";
import type { ModelConfig, Provider, ProviderConnection, Settings } from "../api/generated/types.gen";
import {
  getSettingsQueryKey,
  getHealthOptions,
  listRunnersOptions,
  setProviderMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { errorText, queryClient, refreshSettings } from "../lib/queries";
import { useApp } from "../lib/app-state";
import { Button } from "./ui/button";
import { AdaptiveOverlay } from "./dialog";
import { Failure, Spinner } from "./feedback";
import { Field, Input, RadioSegments, SavedSecret, Select } from "./form";
import { cliPresetProviderId, cliSetupHint, ProviderModels, uniqueProviderId } from "./provider-models";
import { CliProviderPicker } from "./cli-provider-picker";
import { ApiChoices, type ProviderChoice } from "./provider-discovery";
import { ProviderQuota } from "./provider-quota";

// The same rule as customID in internal/settings.
const providerId = /^[a-z0-9][a-z0-9-]{0,39}$/;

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

function slug(name: string) {
  return name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-|-$/g, "")
    .slice(0, 40);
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
  onRemove,
  onClose,
}: {
  settings: Settings;
  existing?: Provider;
  onRemove: (provider: Provider) => void;
  onClose: () => void;
}) {
  const { notify } = useApp();
  const accountMode = useQuery(getHealthOptions()).data?.manageUsers !== undefined;
  const [modelNames, setModelNames] = useState(initial?.models.join(", ") ?? "");

  const explicitModels = modelNames
    .split(",")
    .map((name) => name.trim())
    .filter(Boolean);

  const apis = Object.keys(settings.apis).filter((value) => value !== "oar");
  const reserved = [...settings.builtins, ...settings.providers].map((p) => p.id);
  // After a save with a listing error, the dialog stays open and edits the saved provider.
  const [saved, setSaved] = useState(initial);
  const existing = settings.providers.find((p) => p.id === saved?.id) ?? saved;

  const [choice, setChoice] = useState<ProviderChoice | "browse-cli" | null>(null);
  const picked = choice && choice !== "browse-cli" ? choice : null;

  const kind = accountMode
    ? "custom"
    : initial
      ? initial.api === "oar"
        ? "oar"
        : initial.api
          ? "custom"
          : "builtin"
      : picked?.kind;

  const builtin = initial?.id ?? "";
  const directory = picked?.kind === "custom" ? picked.directory : undefined;
  const directoryId = existing?.directoryId ?? directory?.id;
  const [connection, setConnection] = useState<ProviderConnection>(initial?.connection ?? {});
  const [sessionToken, setSessionToken] = useState("");
  const [name, setName] = useState(initial?.name ?? "");
  const [id, setId] = useState(initial?.id ?? "");
  const [idEdited, setIdEdited] = useState(false);
  const [nameEdited, setNameEdited] = useState(false);
  const [advanced, setAdvanced] = useState(false);
  const defaultApi = apis.includes("openai-completions") ? "openai-completions" : (apis[0] ?? "");
  const missingAzureAddress = initial?.directoryId === "azure" && !initial.baseUrl;
  const missingCloudflareAccount = initial?.baseUrl.includes("{CLOUDFLARE_");

  const initialApi = missingAzureAddress
    ? "azure-openai"
    : missingCloudflareAccount
      ? "openai-completions"
      : initial?.api;

  const [api, setApi] = useState(initialApi && initialApi !== "oar" ? initialApi : defaultApi);
  const [url, setUrl] = useState(missingCloudflareAccount ? "" : (initial?.baseUrl ?? ""));
  const [args, setArgs] = useState(initial?.args ?? "");

  const [runnerId, setRunnerId] = useState(initial?.runnerId === "local" ? "" : (initial?.runnerId ?? ""));

  const connectionFields = [
    ...(api === "azure-openai"
      ? ([
          ["resource", "Azure resource"],
          ["deployment", "Deployment"],
          ["apiVersion", "API version"],
        ] as const)
      : []),
    ...(api === "bedrock-converse-stream"
      ? ([
          ["region", "AWS region"],
          ["accessKeyId", "Access key ID (optional)"],
        ] as const)
      : []),
    ...(directoryId === "cloudflare-workers-ai" || directoryId === "cloudflare-ai-gateway"
      ? ([["accountId", "Cloudflare account ID"]] as const)
      : []),
    ...(directoryId === "cloudflare-ai-gateway" ? ([["gatewayId", "Cloudflare gateway ID"]] as const) : []),
  ];

  const endpointChanged =
    !!existing?.api &&
    existing.api !== "oar" &&
    (existing.api !== api ||
      existing.baseUrl !== url.trim() ||
      connectionFields.some(([field]) => (existing.connection?.[field] ?? "") !== (connection[field] ?? "")));

  const derivedBase =
    (api === "azure-openai" && !!connection.resource) ||
    (api === "bedrock-converse-stream" && !!connection.region) ||
    (!!connection.accountId &&
      (directoryId === "cloudflare-workers-ai" ||
        (directoryId === "cloudflare-ai-gateway" && !!connection.gatewayId)));

  const requiresKey =
    !!directoryId ||
    (endpointChanged && existing?.keySet) ||
    api === "azure-openai" ||
    api === "bedrock-converse-stream";

  const keyLabel =
    api === "bedrock-converse-stream"
      ? connection.accessKeyId
        ? "AWS secret access key"
        : "AWS bearer token"
      : "API Key";

  const savedKey = existing?.keySet && !endpointChanged;
  const [key, setKey] = useState("");
  const [replace, setReplace] = useState(!initial?.keySet);
  const [builtinIDs, setBuiltinIDs] = useState(initial?.models.join(", ") ?? "");

  const builtinModels = builtinIDs
    .split(",")
    .map((modelId) => modelId.trim())
    .filter(Boolean);

  const [allModels, setAllModels] = useState(!initial?.models.length);
  const [models, setModels] = useState<string[]>(initial?.models ?? []);
  const [modelConfigs, setModelConfigs] = useState<Record<string, ModelConfig>>(initial?.modelConfigs ?? {});
  const [tried, setTried] = useState(false);
  const targetId = kind === "builtin" ? builtin : id;
  const isCli = kind === "oar";
  // No change event covers Machine state, so read it fresh each time the form opens.
  const runners = useQuery({ ...listRunnersOptions(), enabled: isCli && !existing, staleTime: 0 });
  const machines = runners.data?.runners.filter((runner) => runner.kind === "runner") ?? [];
  const invalidRuntime = kind === "oar" && (!args || /^-|[\p{White_Space}\p{Cc}]/u.test(args));

  const save = useMutation({
    ...setProviderMutation(),
    onSuccess: async (result) => {
      setKey("");
      setSessionToken("");
      setReplace(false);
      setSaved(result);

      if (result.error) setAdvanced(true);

      if (result.baseUrl !== url.trim()) setUrl(result.baseUrl);
      await refreshSettings();

      if (!result.error) {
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
      setSessionToken("");
      await refreshSettings();
      const fresh = queryClient.getQueryData<Settings>(getSettingsQueryKey());

      const applied = fresh?.providers.find((p) => p.id === variables.path.providerId);

      if (applied) setSaved(applied);
    },
  });

  const errors: Partial<Record<"id" | "name" | "url" | "key" | "args" | "models", string>> = {};

  if (kind === "builtin") {
    if (!existing?.keySet && !key.trim()) errors.key = "Enter an API key.";
  } else if (kind) {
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
      if (invalidRuntime) errors.args = "Enter one runtime name without spaces or a leading dash.";
    } else {
      const materialized = derivedBase && (!url.trim() || url.includes("{CLOUDFLARE_"));

      const keepsLegacyBedrock =
        api === "bedrock-converse-stream" && !!existing && !endpointChanged && !url.trim();

      const problem = materialized || keepsLegacyBedrock ? "" : urlError(url.trim());

      if (requiresKey && !savedKey && !key.trim()) errors.key = "Enter a key for this connection.";

      if (problem) errors.url = problem;
    }

    if (accountMode && !url.trim().startsWith("https://")) errors.url = "Enter an HTTPS URL.";

    if (accountMode && !explicitModels.length) errors.models = "Enter at least one model ID.";

    if (accountMode && endpointChanged && existing.keySet && !key.trim())
      errors.key = "Enter a key for the new endpoint.";

    if (
      !accountMode &&
      (!allModels || (!directoryId && (api === "azure-openai" || api === "bedrock-converse-stream"))) &&
      !models.length
    )
      errors.models = "Choose at least one model, or enable all models.";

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
    if (!kind || kind === "builtin") return null;

    if (directoryId) return { directoryId, api };

    if (api === "azure-openai" || api === "bedrock-converse-stream") return null;

    if (kind === "oar") {
      return invalidRuntime ? null : { api: kind, command: "dex-oar", args: args.trim(), runnerId };
    }

    return urlError(url.trim())
      ? null
      : {
          providerId: endpointChanged ? undefined : existing?.id,
          api,
          baseUrl: url.trim(),
          apiKey: key.trim() || undefined,
        };
  }, [kind, directoryId, endpointChanged, existing?.id, api, url, key, invalidRuntime, args, runnerId]);

  function choose(next: ProviderChoice | "browse-cli" | null) {
    setAdvanced(false);
    setNameEdited(false);
    const entry = next && next !== "browse-cli" && next.kind === "custom" ? next.directory : undefined;
    const runtime = next && next !== "browse-cli" && next.kind === "oar" ? next : null;
    setName(runtime?.name ?? entry?.name ?? "");
    setNameEdited(!!entry);
    setId(
      runtime?.runtime
        ? cliPresetProviderId(runtime.runtime, runtime.runnerName, reserved)
        : entry
          ? uniqueProviderId(slug(`${entry.id.slice(0, 29)}-connection`), reserved)
          : "",
    );
    setIdEdited(!!runtime?.runtime || !!entry);
    setRunnerId(runtime && runtime.runnerId !== "local" ? runtime.runnerId : "");
    setArgs(runtime?.runtime ?? "");
    setApi(entry?.api ?? defaultApi);
    setConnection(entry?.api === "bedrock-converse-stream" ? { region: "us-east-1" } : {});
    setUrl(entry?.baseUrl.includes("{") ? "" : (entry?.baseUrl ?? ""));
    setSessionToken("");
    setKey("");
    setBuiltinIDs("");
    setAllModels(true);
    setModels([]);
    setModelConfigs({});
    setTried(false);
    save.reset();
    setChoice(next);
  }

  function submit() {
    setTried(true);

    if (errors.id || errors.name || errors.models) setAdvanced(true);

    if (!kind || !valid || save.isPending) return;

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
      directoryId,
      connection,
      sessionToken: sessionToken.trim() || undefined,
      modelConfigs: Object.keys(activeConfigs).length ? activeConfigs : undefined,
    };

    save.mutate({
      path: { providerId: targetId },
      body:
        kind === "builtin"
          ? { api: "", apiKey: key.trim(), models: builtinModels }
          : {
              name: name.trim(),
              ...(isCli
                ? {
                    api: kind,
                    command: "dex-oar",
                    args: args.trim(),
                    runnerId,
                  }
                : customBody),
              models: accountMode ? explicitModels : allModels ? [] : models,
            },
    });
  }

  const failure = save.error ? errorText(save.error) : "";

  const browseCli = choice === "browse-cli";
  const showForm = !!kind;

  const title = existing
    ? `Edit ${existing.name}`
    : isCli
      ? "Connect a CLI"
      : picked
        ? `Connect ${picked.name}`
        : browseCli
          ? "Add CLI provider"
          : "Add provider";

  const listingFailure = save.data?.error || existing?.error || saved?.error;

  return (
    <AdaptiveOverlay
      showClose
      description={existing ? `${isCli ? `CLI · ${args}` : "API"} · ID ${existing.id}` : undefined}
      title={title}
      pending={save.isPending}
      onClose={onClose}
      footer={
        showForm ? (
          <>
            <Button variant="secondary" onClick={onClose} disabled={save.isPending}>
              Cancel
            </Button>
            <Button onClick={submit} disabled={save.isPending}>
              {save.isPending ? (
                <Spinner className="border-primary-foreground/30 border-t-primary-foreground" />
              ) : null}
              {save.isPending ? "Saving and listing models…" : existing ? "Save changes" : "Save provider"}
            </Button>
          </>
        ) : null
      }
    >
      {!accountMode && !existing ? (
        <fieldset disabled={save.isPending} className="flex min-w-0 flex-col gap-4">
          <RadioSegments
            label="Provider type"
            options={[
              { value: "api", label: "API" },
              { value: "cli", label: "CLI" },
            ]}
            value={browseCli || isCli ? "cli" : "api"}
            onChange={(type) => choose(type === "api" ? null : "browse-cli")}
          />
          {picked ? (
            <Button
              variant="ghost"
              className="justify-start rounded-md px-0 text-muted-foreground max-sm:h-11"
              onClick={() => choose(isCli ? "browse-cli" : null)}
            >
              <ArrowLeft aria-hidden /> {isCli ? "Change tool" : "Change provider"}
            </Button>
          ) : browseCli ? (
            <p className="text-sm text-muted-foreground">
              Use the CLI credentials on the Runner. Billing depends on how you signed in.
            </p>
          ) : (
            <>
              <p className="text-sm text-muted-foreground">
                Choose a provider. API usage can cost extra even if you have a subscription.
              </p>
              <ApiChoices settings={settings} onChoose={choose} />
            </>
          )}
        </fieldset>
      ) : null}
      {browseCli ? (
        <CliProviderPicker
          settings={settings}
          onManual={(runner, runtime, label, runnerName) =>
            choose({ kind: "oar", runnerId: runner, runtime, name: label, runnerName })
          }
        />
      ) : showForm ? (
        <>
          {existing && isCli ? (
            <>
              <ProviderQuota providerId={existing.id} />
              <p className="text-xs text-muted-foreground">
                Add a connection to change the Runner or runtime. Native tools have full access without
                confirmation.
              </p>
            </>
          ) : null}
          {listingFailure ? (
            <Failure title="Listing failed" error={listingFailure}>
              <p>
                The provider stays saved.{" "}
                {kind === "builtin"
                  ? "Catalog access does not use your API key."
                  : isCli
                    ? cliSetupHint
                    : "Check the connection and API key."}
              </p>
              <Button className="mt-2" size="sm" variant="outline" onClick={submit} disabled={save.isPending}>
                {save.isPending ? "Listing…" : "Retry"}
              </Button>
            </Failure>
          ) : null}
          {failure ? (
            <Failure
              title={existing ? "Could not apply provider changes" : "Provider not saved"}
              error={save.variables?.body.apiKey ? `${failure} Enter the API key again to retry.` : failure}
            />
          ) : null}
          <form
            className="flex flex-col gap-4"
            noValidate
            aria-busy={save.isPending}
            onSubmit={(e) => {
              e.preventDefault();
              submit();
            }}
          >
            <fieldset disabled={save.isPending} className="flex min-w-0 flex-col gap-4">
              {connectionFields.map(([field, label]) => (
                <Field key={field} label={label}>
                  {({ id: inputId }) => (
                    <Input
                      id={inputId}
                      value={connection[field] ?? ""}
                      onChange={(e) => {
                        setConnection({ ...connection, [field]: e.target.value.trim() });
                        setKey("");
                        setSessionToken("");

                        if (["resource", "accountId", "gatewayId", "region"].includes(field)) setUrl("");
                      }}
                    />
                  )}
                </Field>
              ))}
              {kind === "custom" ? (
                <Field
                  label="API Base"
                  hint={
                    derivedBase ? "Leave blank to use the address from the connection fields." : undefined
                  }
                  error={show("url")}
                >
                  {({ id: field, describedBy, invalid }) => (
                    <Input
                      id={field}
                      type="url"
                      aria-describedby={describedBy}
                      aria-invalid={invalid}
                      className="font-mono"
                      placeholder={examples.get(api)}
                      value={url}
                      onChange={(e) => {
                        const value = e.target.value;
                        setUrl(value);
                        setKey("");
                        setSessionToken("");

                        if (!existing && !nameEdited) {
                          const host = URL.parse(value)?.hostname ?? "";
                          setName(host);

                          if (!idEdited) setId(uniqueProviderId(slug(host) || "api", reserved));
                        }
                      }}
                    />
                  )}
                </Field>
              ) : null}
              {isCli ? null : savedKey && !replace ? (
                <SavedSecret
                  label={keyLabel}
                  text="Saved key ••••"
                  hint="Dex never shows a saved key."
                  action="Replace key"
                  onReplace={() => setReplace(true)}
                />
              ) : (
                <Field
                  label={keyLabel}
                  hint={
                    endpointChanged && existing.keySet
                      ? "Enter a new key for the changed connection."
                      : !requiresKey && kind === "custom"
                        ? "Optional for local servers."
                        : "Dex never displays a saved key."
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
                        savedKey
                          ? "Empty keeps the saved key"
                          : kind === "custom" && !requiresKey
                            ? "Optional"
                            : undefined
                      }
                      value={key}
                      onChange={(e) => setKey(e.target.value)}
                    />
                  )}
                </Field>
              )}

              {api === "bedrock-converse-stream" && connection.accessKeyId && (!savedKey || replace) && (
                <Field label="AWS session token" hint="Optional for long-term access keys.">
                  {({ id: inputId }) => (
                    <Input
                      id={inputId}
                      type="password"
                      autoComplete="new-password"
                      value={sessionToken}
                      onChange={(e) => setSessionToken(e.target.value)}
                    />
                  )}
                </Field>
              )}
              {!accountMode && directoryId ? (
                <ProviderModels
                  input={listInput}
                  autoList
                  isCli={false}
                  all={allModels}
                  onAllChange={setAllModels}
                  selected={models}
                  onSelectedChange={setModels}
                  configs={modelConfigs}
                  onConfigsChange={setModelConfigs}
                  error={show("models")}
                />
              ) : null}
              {!accountMode && !isCli ? (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="w-full justify-between rounded-none border-0 border-t border-border px-0 max-sm:h-11"
                  aria-expanded={advanced}
                  onClick={() => setAdvanced(!advanced)}
                >
                  Advanced <ChevronDown aria-hidden className={advanced ? "rotate-180" : ""} />
                </Button>
              ) : null}
              {accountMode || isCli || advanced ? (
                <div className="flex min-w-0 flex-col gap-4">
                  {isCli && !existing ? (
                    <Field label="Runner" hint="Dex lists models and runs the CLI here.">
                      {({ id: field, describedBy }) => (
                        <Select
                          id={field}
                          aria-describedby={describedBy}
                          value={runnerId}
                          disabled={save.isPending}
                          onChange={(e) => {
                            setRunnerId(e.target.value);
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

                  {kind !== "builtin" ? (
                    <>
                      <div className={existing ? "flex flex-col" : "grid gap-4 sm:grid-cols-2"}>
                        <Field label="Name" error={show("name")}>
                          {({ id: field, describedBy, invalid }) => (
                            <Input
                              id={field}
                              aria-describedby={describedBy}
                              aria-invalid={invalid}
                              value={name}
                              placeholder={isCli ? "Work" : "LM Studio"}
                              onChange={(e) => {
                                setNameEdited(true);
                                setName(e.target.value);

                                if (!idEdited)
                                  setId(uniqueProviderId(slug(e.target.value) || "api", reserved));
                              }}
                            />
                          )}
                        </Field>
                        {existing ? null : (
                          <Field
                            label="Provider ID"
                            hint="The model prefix. Fixed after save."
                            error={show("id")}
                          >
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
                        existing ? null : (
                          <Field
                            label="Runtime"
                            error={show("args")}
                            hint={
                              "Enter one runtime ID, such as claude, codex or antigravity. Uses the built-in dex-oar runtime (requires Node.js 24+). Native tools have Full access without confirmation."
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
                                onChange={(e) => setArgs(e.target.value)}
                              />
                            )}
                          </Field>
                        )
                      ) : (
                        <Field label="Protocol" hint={existing ? undefined : notes.get(api)}>
                          {({ id: field, describedBy }) => (
                            <Select
                              id={field}
                              aria-describedby={describedBy}
                              value={api}
                              onChange={(e) => {
                                setApi(e.target.value);
                                setConnection({});
                                setKey("");
                                setSessionToken("");
                              }}
                            >
                              {apis.map((value) => (
                                <option key={value} value={value}>
                                  {settings.apis[value]}
                                </option>
                              ))}
                            </Select>
                          )}
                        </Field>
                      )}
                    </>
                  ) : null}

                  {accountMode ? (
                    <Field
                      label="Model IDs"
                      hint="Separate IDs with commas. Only these models are available."
                      error={show("models")}
                    >
                      {({ id: field, describedBy, invalid }) => (
                        <Input
                          id={field}
                          aria-describedby={describedBy}
                          aria-invalid={invalid}
                          value={modelNames}
                          onChange={(e) => setModelNames(e.target.value)}
                        />
                      )}
                    </Field>
                  ) : directoryId ? null : kind === "builtin" ? (
                    <Field
                      label="Model IDs"
                      hint="Leave blank to use models.dev, or enter IDs separated by commas. Check access with your provider."
                      error={show("models")}
                    >
                      {({ id: field, describedBy, invalid }) => (
                        <Input
                          id={field}
                          spellCheck={false}
                          aria-describedby={describedBy}
                          aria-invalid={invalid}
                          className="font-mono"
                          value={builtinIDs}
                          onChange={(e) => setBuiltinIDs(e.target.value)}
                        />
                      )}
                    </Field>
                  ) : (
                    <ProviderModels
                      input={listInput}
                      autoList={!!existing}
                      isCli={isCli}
                      all={allModels}
                      onAllChange={setAllModels}
                      selected={models}
                      onSelectedChange={setModels}
                      configs={modelConfigs}
                      onConfigsChange={kind === "custom" ? setModelConfigs : undefined}
                      error={show("models")}
                    />
                  )}
                </div>
              ) : null}
              <button type="submit" hidden />
            </fieldset>
          </form>
          {existing && !accountMode ? (
            <Button
              className="self-start"
              variant="destructive"
              disabled={save.isPending}
              onClick={() => onRemove(existing)}
            >
              Remove provider
            </Button>
          ) : null}
        </>
      ) : null}
    </AdaptiveOverlay>
  );
}
