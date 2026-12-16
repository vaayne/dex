import { useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import type { Bot, Provider, Settings } from "../api/generated/types.gen";
import {
  deleteProviderMutation,
  getSettingsOptions,
  listBotsOptions,
  listModelsOptions,
  listRunnersOptions,
  setProviderMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { refreshSettings } from "../lib/queries";
import { saveBot } from "../lib/bot";
import { useApp } from "../lib/app-state";
import { ProviderDialog } from "../components/provider-dialog";
import { formatTokenCount } from "../components/provider-models";
import { ProviderQuota } from "../components/provider-quota";
import { ProviderUpdate } from "../components/provider-update";
import { Confirm } from "../components/confirm";
import { Failure, Loading, Spinner } from "../components/feedback";
import { Field, Select } from "../components/form";
import { Empty, Facts, Mono, Note, Panel, Section } from "../components/page";
import { Button } from "../components/ui/button";
import { Badge } from "../components/ui/badge";
import { SettingsPage } from "../components/settings-switcher";

// The bots that have a model from each provider. A bot without a model ID uses none.
type Users = Map<string, Bot[]>;

function usersOf(bots: Bot[]): Users {
  const users: Users = new Map();

  for (const bot of bots) {
    const providers = new Set<string>();

    if (bot.modelId) providers.add(bot.provider);

    if (bot.fallbackModelId) providers.add(bot.fallbackProvider);

    for (const provider of providers) {
      users.set(provider, [...(users.get(provider) ?? []), bot]);
    }
  }

  return users;
}

export function ProvidersPage() {
  const [dialog, setDialog] = useState<Provider | "new" | null>(null);
  const [remove, setRemove] = useState<Provider | null>(null);
  const settings = useQuery(getSettingsOptions());
  const bots = useQuery(listBotsOptions());
  const failed = settings.error ?? bots.error;

  const data: Data | undefined =
    settings.data && bots.data ? { settings: settings.data, users: usersOf(bots.data.bots) } : undefined;

  return (
    <SettingsPage
      page="/settings/providers"
      title="Providers"
      description="A provider connects Dex to a model service or a local CLI. Each bot chooses its model from one of them."
      actions={<Button onClick={() => setDialog("new")}>Add provider</Button>}
    >
      {data ? (
        <>
          <Connections {...data} onEdit={setDialog} onRemove={setRemove} />
          <Section title="Keys" caption="Write-only.">
            <Panel>
              <Facts
                rows={[
                  ["Where keys are stored", <Mono key="s">control.sqlite in the data directory</Mono>],
                  ["Shown in the web", "Never. Only whether a key is saved"],
                  ["To change a key", "Edit the provider and replace the key"],
                ]}
              />
            </Panel>
          </Section>
          {dialog ? (
            <ProviderDialog
              settings={data.settings}
              existing={dialog === "new" ? undefined : dialog}
              onClose={() => setDialog(null)}
            />
          ) : null}
          {remove ? (
            <RemoveProvider
              provider={remove}
              users={data.users.get(remove.id) ?? []}
              onClose={() => setRemove(null)}
            />
          ) : null}
        </>
      ) : failed ? (
        <div className="px-5 py-8 sm:px-8">
          <Failure
            title="Could not load settings"
            error={failed}
            retry={() => void Promise.all([settings.refetch(), bots.refetch()])}
          />
        </div>
      ) : (
        <Loading />
      )}
    </SettingsPage>
  );
}

type Data = { settings: Settings; users: Users };

function Connections({
  settings,
  users,
  onEdit,
  onRemove,
}: Data & {
  onEdit: (provider: Provider) => void;
  onRemove: (provider: Provider) => void;
}) {
  const models = useQuery(listModelsOptions());
  const failed = settings.providers.filter((p) => p.error).length;
  const count = models.data?.models.length;

  return (
    <Section
      title="Connections"
      caption={
        settings.providers.length
          ? `${settings.providers.length} saved${count === undefined ? "" : ` · ${count} models`}`
          : undefined
      }
      action={
        failed ? (
          <Badge variant="destructive" className="h-5 px-2 text-xs">
            {failed} {failed === 1 ? "needs" : "need"} attention
          </Badge>
        ) : null
      }
    >
      {settings.providers.length ? (
        <div className="flex flex-col gap-3">
          {settings.providers.map((p) => (
            <ProviderCard
              key={p.id}
              provider={p}
              settings={settings}
              users={users.get(p.id) ?? []}
              onEdit={() => onEdit(p)}
              onRemove={() => onRemove(p)}
            />
          ))}
          <Note>
            <strong className="font-medium text-foreground">Saved is not the same as working.</strong> dex
            saves a provider first, then lists its models. A failed listing keeps the provider saved and shows
            the error on its card. A listed model can still fail when a bot calls it.
          </Note>
        </div>
      ) : (
        <Empty title="No providers yet">
          Add a built-in service, a custom HTTP endpoint, or a local CLI that supports ACP.
        </Empty>
      )}
    </Section>
  );
}

function ProviderCard({
  provider: p,
  settings,
  users,
  onEdit,
  onRemove,
}: {
  provider: Provider;
  settings: Settings;
  users: Bot[];
  onEdit: () => void;
  onRemove: () => void;
}) {
  const { notify } = useApp();
  const models = useQuery(listModelsOptions());
  const own = models.data?.models.filter((m) => m.provider === p.id);
  const runners = useQuery({ ...listRunnersOptions(), enabled: !!p.runnerId });
  const machine = runners.data?.runners.find((runner) => runner.id === p.runnerId);

  const used = new Set(
    users.flatMap((bot) =>
      [
        bot.provider === p.id ? bot.modelId : "",
        bot.fallbackProvider === p.id ? bot.fallbackModelId : "",
      ].filter(Boolean),
    ),
  );

  // A save with an empty key keeps the saved key, and makes the worker list the models again.
  const retry = useMutation({
    ...setProviderMutation(),
    onSuccess: async (result) => {
      await refreshSettings();
      notify(
        result.error
          ? `${p.name}: model listing failed again.`
          : `${p.name}: ${result.modelCount ?? 0} models found.`,
      );
    },
  });

  const isAcp = p.api === "acp";
  const rows: [string, ReactNode][] = [];

  if (isAcp) {
    rows.push(["Runner", p.runnerId && p.runnerId !== "local" ? (machine?.name ?? p.runnerId) : "Local"]);
    rows.push(["CLI command", <Mono key="c">{p.command}</Mono>]);

    if (p.args) rows.push(["Arguments", <Mono key="a">{p.args}</Mono>]);
  } else {
    rows.push(["Connection", p.api ? `${settings.apis[p.api] ?? p.api} · custom` : "Built-in"]);

    if (p.baseUrl) rows.push(["Base URL", <Mono key="u">{p.baseUrl}</Mono>]);
    rows.push([
      "API key",
      p.keySet ? (
        <span key="k" className="text-muted-foreground">
          Saved · write-only
        </span>
      ) : (
        <span key="k" className={p.api ? "text-muted-foreground" : "text-orange"}>
          {p.api ? "None · dex sends “none”" : "Missing"}
        </span>
      ),
    ]);
  }

  rows.push([
    "Models",
    p.error ? (
      <span key="m" className="text-red">
        Listing failed
      </span>
    ) : (
      <span key="m" className="font-mono text-xs tabular-nums">
        {own?.length ?? p.modelCount ?? 0} {p.models.length ? "enabled" : isAcp ? "discovered" : "listed"}
      </span>
    ),
  ]);

  return (
    <Panel>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-border px-4 py-3">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
          <h3 className="text-sm font-medium text-foreground">{p.name}</h3>
          <Mono className="text-xs text-muted-foreground">{p.id}</Mono>
          {isAcp ? <Badge variant="secondary">Local CLI</Badge> : null}
          {users.length ? (
            <Badge variant="secondary" className="h-5 max-w-full bg-primary/10 px-2 text-xs text-primary">
              <span className="truncate">Used by {users.map((bot) => bot.name).join(", ")}</span>
            </Badge>
          ) : null}
        </div>
        {isAcp ? <ProviderUpdate providerId={p.id} name={p.name} /> : null}
        <Button size="xs" variant="ghost" onClick={onEdit} aria-label={`Edit ${p.name}`}>
          Edit
        </Button>
        <Button
          size="xs"
          variant="ghost"
          className="text-red"
          onClick={onRemove}
          aria-label={`Remove ${p.name}`}
        >
          Remove
        </Button>
      </div>
      <Facts rows={rows} />
      {p.error ? (
        <div className="border-t border-border p-3">
          <Failure title="Model listing failed. The provider is still saved.">
            <p className="font-mono text-xs">{p.error}</p>
            <div className="mt-2 flex flex-wrap items-center gap-2">
              <Button
                size="xs"
                variant="secondary"
                disabled={retry.isPending}
                onClick={() =>
                  retry.mutate({
                    path: { providerId: p.id },
                    body: {
                      api: p.api,
                      name: p.name,
                      models: p.models,
                      ...(isAcp
                        ? {
                            command: p.command,
                            args: p.args,
                            autoApprove: p.autoApprove,
                            runnerId: p.runnerId ?? "",
                          }
                        : {
                            baseUrl: p.baseUrl,
                            apiKey: "",
                            modelConfigs: p.modelConfigs,
                          }),
                    },
                  })
                }
              >
                {retry.isPending ? <Spinner /> : null}
                {retry.isPending ? "Listing…" : "Retry listing"}
              </Button>
              <span className="text-xs text-muted-foreground">
                {isAcp ? "Check the CLI command and login" : "Check the base URL and the key"}, or enter model
                IDs in Edit.
              </span>
            </div>
          </Failure>
        </div>
      ) : null}
      {retry.isError ? (
        <div className="border-t border-border p-3">
          <Failure title="Could not retry the listing" error={retry.error} />
        </div>
      ) : null}
      {models.isError ? (
        <p className="border-t border-border px-4 py-3 text-xs text-red">Could not load the models.</p>
      ) : !p.error && own?.length ? (
        <ul
          aria-label={`${p.name} models`}
          className="flex flex-wrap gap-1.5 border-t border-border px-4 py-3"
        >
          {own.map((m) => {
            const parts = [m.id];

            if (m.contextWindow) parts.push(`${formatTokenCount(m.contextWindow)} ctx`);

            if (m.maxOutputTokens) parts.push(`${formatTokenCount(m.maxOutputTokens)} out`);

            if (m.reasoning) parts.push("Reasoning");

            if (m.input.includes("image")) parts.push("Vision");

            return (
              <li
                key={m.id}
                title={parts.join(" · ")}
                className={
                  used.has(m.id)
                    ? "inline-flex h-6 max-w-full items-center rounded-full bg-primary/10 px-2.5 text-xs font-medium text-primary"
                    : "inline-flex h-6 max-w-full items-center rounded-full bg-muted px-2.5 text-xs font-medium text-muted-foreground shadow-card"
                }
              >
                <span className="truncate">{m.name}</span>
              </li>
            );
          })}
        </ul>
      ) : null}
      {isAcp && !p.error ? <ProviderQuota providerId={p.id} name={p.name} /> : null}
    </Panel>
  );
}

function RemoveProvider({
  provider,
  users,
  onClose,
}: {
  provider: Provider;
  users: Bot[];
  onClose: () => void;
}) {
  const { notify } = useApp();
  const models = useQuery(listModelsOptions());
  const current = users.length > 0;
  const names = users.map((bot) => bot.name).join(", ");
  const others = models.data?.models.filter((m) => m.provider !== provider.id) ?? [];
  const [next, setNext] = useState("");

  const remove = useMutation({
    ...deleteProviderMutation(),
    onSettled: () => refreshSettings(),
  });

  // The bot models are separate saves. They run only after the provider is gone. A bot that
  // changed its provider since the dialog opened keeps its new model.
  const replace = useMutation({
    mutationFn: async () => {
      const model = others.find((m) => `${m.provider}/${m.id}` === next);

      await Promise.all(
        users.map((user) =>
          saveBot(user.id!, (bot) => {
            const none = { provider: "", modelId: "" };

            const fallback =
              bot.fallbackProvider === provider.id
                ? none
                : { provider: bot.fallbackProvider, modelId: bot.fallbackModelId };

            if (bot.provider !== provider.id) {
              return { ...bot, fallbackProvider: fallback.provider, fallbackModelId: fallback.modelId };
            }

            // Without a replacement, the fallback model becomes the model.
            const primary = model ? { provider: model.provider, modelId: model.id } : fallback;
            const rest = model ? fallback : none;

            return {
              ...bot,
              provider: primary.provider,
              modelId: primary.modelId,
              fallbackProvider: rest.provider,
              fallbackModelId: rest.modelId,
            };
          }),
        ),
      );
    },
  });

  async function confirm() {
    if (!remove.isSuccess) await remove.mutateAsync({ path: { providerId: provider.id } });

    if (current) await replace.mutateAsync();
    onClose();
    notify(
      current && !next
        ? `Removed ${provider.name}. ${names} ${users.length === 1 ? "has" : "have"} no model now.`
        : `Removed ${provider.name}.`,
    );
  }

  return (
    <Confirm
      title={`Remove ${provider.name}?`}
      description="dex forgets the provider and its saved key. Past answers keep their model label."
      confirmLabel={remove.isSuccess ? "Save bot models" : "Remove provider"}
      onCancel={onClose}
      onConfirm={() => void confirm().catch(() => {})}
      pending={remove.isPending || replace.isPending}
      error={remove.error ?? replace.error}
    >
      {remove.isSuccess && replace.isError ? (
        <Note tone="warn">The provider is removed. Some bot models did not change; try again.</Note>
      ) : null}
      {current ? (
        <div className="flex flex-col gap-3 rounded-md bg-orange-tint p-3">
          <p className="text-sm font-medium text-foreground">
            {names} {users.length === 1 ? "uses" : "use"} this provider now.
          </p>
          <Field label={users.length === 1 ? "After removal, the bot uses" : "After removal, these bots use"}>
            {({ id }) => (
              <Select
                id={id}
                value={next}
                disabled={remove.isPending || replace.isPending}
                onChange={(e) => setNext(e.target.value)}
              >
                <option value="">No model. Choose one later. Sending stops.</option>
                {others.map((m) => (
                  <option key={`${m.provider}/${m.id}`} value={`${m.provider}/${m.id}`}>
                    {m.provider} · {m.name}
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
