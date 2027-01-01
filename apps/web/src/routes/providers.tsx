import { useId, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ChevronRight, Plus } from "lucide-react";
import type { Bot, Provider } from "../api/generated/types.gen";
import {
  deleteProviderMutation,
  getSettingsOptions,
  listBotsOptions,
  listModelsOptions,
  listRunnersOptions,
  setProviderMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { refreshSettings } from "../lib/queries";
import { findModelChoice, saveBot } from "../lib/bot";
import { useApp } from "../lib/app-state";
import { BotAvatarStack } from "../components/bot-avatar";
import { ProviderDialog } from "../components/provider-dialog";
import { ProviderLogo, providerKind } from "../components/provider-logo";
import { ProviderGroups } from "../components/provider-groups";
import { ProviderQuota } from "../components/provider-quota";
import { Confirm } from "../components/confirm";
import { Failure, Loading, Spinner } from "../components/feedback";
import { Field, Select } from "../components/form";
import { Empty, InsetCard, Note } from "../components/page";
import { Button } from "../components/ui/button";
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
  const [dialog, setDialog] = useState<{ existing?: Provider } | null>(null);
  const [remove, setRemove] = useState<Provider | null>(null);
  const settings = useQuery(getSettingsOptions());
  const bots = useQuery(listBotsOptions());
  const runners = useQuery(listRunnersOptions());
  const machines = runners.data?.runners ?? [];
  const failed = settings.error ?? bots.error;
  const users = usersOf(bots.data?.bots ?? []);
  const providers = settings.data?.providers ?? [];
  const issues = providers.filter((p) => p.error);

  return (
    <SettingsPage
      page="/settings/providers"
      title="Providers"
      description={
        providers.length
          ? `${providers.length} ${providers.length === 1 ? "connection" : "connections"}${issues.length ? ` · ${issues.length} failed to list models` : ""}`
          : undefined
      }
      actions={
        <Button onClick={() => setDialog({})} disabled={!settings.data || !bots.data}>
          <Plus aria-hidden /> Add provider
        </Button>
      }
    >
      {settings.data && bots.data ? (
        <div className="space-y-6">
          {providers.length ? (
            <InsetCard className="@container divide-y divide-border" aria-label="Provider connections">
              {providers.map((provider) => (
                <ProviderRow
                  key={provider.id}
                  provider={provider}
                  runnerName={machines.find((runner) => runner.id === provider.runnerId)?.name}
                  users={users.get(provider.id) ?? []}
                  onEdit={() => setDialog({ existing: provider })}
                />
              ))}
            </InsetCard>
          ) : (
            <Empty title="No providers yet" />
          )}
          <ProviderGroups
            key={JSON.stringify(settings.data.providerGroups)}
            providers={providers}
            saved={settings.data.providerGroups}
          />
          {dialog ? (
            <ProviderDialog
              settings={settings.data}
              existing={dialog.existing}
              onRemove={setRemove}
              onClose={() => setDialog(null)}
            />
          ) : null}
          {remove ? (
            <RemoveProvider
              provider={remove}
              users={users.get(remove.id) ?? []}
              onClose={() => setRemove(null)}
              onRemoved={() => {
                setRemove(null);
                setDialog(null);
              }}
            />
          ) : null}
        </div>
      ) : failed ? (
        <Failure
          title="Could not load settings"
          error={failed}
          retry={() => void Promise.all([settings.refetch(), bots.refetch()])}
        />
      ) : (
        <Loading />
      )}
    </SettingsPage>
  );
}

function ProviderRow({
  provider: p,
  runnerName,
  users,
  onEdit,
}: {
  provider: Provider;
  runnerName?: string;
  users: Bot[];
  onEdit: () => void;
}) {
  const { notify } = useApp();
  const descriptionId = useId();
  const statusId = `${descriptionId}-status`;
  const isCli = p.api === "oar";
  const count = p.modelCount ?? 0;

  const subtitle = isCli
    ? `CLI · ${p.runnerId && p.runnerId !== "local" ? (runnerName ?? p.runnerId) : "Local"}`
    : `API · ${count} ${count === 1 ? "model" : "models"}`;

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

  return (
    <div>
      <Button
        variant="ghost"
        className="grid h-auto min-h-16 w-full grid-cols-[minmax(0,1fr)_auto] gap-x-3 gap-y-2 rounded-none px-3 py-3 text-left sm:px-4 @lg:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)_auto]"
        aria-label={`Edit ${p.name}`}
        aria-describedby={isCli || p.error ? `${descriptionId} ${statusId}` : descriptionId}
        aria-haspopup="dialog"
        onClick={onEdit}
      >
        <span className="flex min-w-0 items-center gap-2.5">
          <span className="grid size-7 shrink-0 place-items-center">
            <ProviderLogo
              kind={
                p.directoryId
                  ? providerKind({ id: p.directoryId, name: p.name })
                  : p.api && !isCli
                    ? "http"
                    : providerKind(p)
              }
              className="size-5 shrink-0"
            />
          </span>
          <span className="flex min-w-0 flex-col">
            <span className="truncate font-medium">{p.name}</span>
            <span id={descriptionId} className="truncate text-xs font-normal text-muted-foreground">
              {subtitle}
              <span className={p.id === p.name.toLowerCase() ? "sr-only" : undefined}>{` · ${p.id}`}</span>
            </span>
          </span>
        </span>
        {isCli && !p.error ? (
          <span
            id={statusId}
            className="col-span-full row-start-2 min-w-0 pl-8 @lg:col-span-1 @lg:row-start-1 @lg:col-start-2 @lg:pl-0"
          >
            <ProviderQuota providerId={p.id} compact />
          </span>
        ) : null}
        <span className="col-start-2 row-start-1 flex items-center gap-2 @lg:col-start-3">
          <BotAvatarStack bots={users} />
          <ChevronRight className="size-4 shrink-0 text-muted-foreground" aria-hidden />
        </span>
      </Button>
      {p.error ? (
        <div className="mx-3 mb-2 flex flex-wrap items-center gap-1 rounded-md bg-red-tint px-2 sm:mx-4">
          <p id={statusId} className="mr-auto text-xs font-medium text-red" title={p.error}>
            Listing failed
          </p>
          <Button
            size="sm"
            className="max-sm:h-11"
            variant="ghost"
            disabled={retry.isPending}
            onClick={() =>
              retry.mutate({
                path: { providerId: p.id },
                body: {
                  api: p.api,
                  name: p.name,
                  models: p.models,
                  command: p.command,
                  args: p.args,
                  runnerId: p.runnerId,
                  baseUrl: p.baseUrl,
                  directoryId: p.directoryId,
                  connection: p.connection,
                  modelConfigs: p.modelConfigs,
                },
              })
            }
          >
            {retry.isPending ? <Spinner /> : null}
            {retry.isPending ? "Listing…" : "Retry"}
          </Button>
        </div>
      ) : null}
      {retry.isError ? (
        <div className="px-3 pb-2">
          <Failure title="Could not retry the listing" error={retry.error} />
        </div>
      ) : null}
    </div>
  );
}

function RemoveProvider({
  provider,
  users,
  onClose,
  onRemoved,
}: {
  provider: Provider;
  users: Bot[];
  onClose: () => void;
  onRemoved: () => void;
}) {
  const { notify } = useApp();
  const models = useQuery(listModelsOptions({ query: { excludeProvider: provider.id } }));
  const readOnly = users.filter((bot) => bot.settingsReadOnly);
  const editable = users.filter((bot) => !bot.settingsReadOnly);
  const current = editable.length > 0;
  const names = editable.map((bot) => bot.name).join(", ");
  const others = models.data?.models ?? [];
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
        editable.map((user) =>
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
            const primaryModel = model ?? findModelChoice(others, fallback.provider, fallback.modelId);

            return {
              ...bot,
              provider: primary.provider,
              modelId: primary.modelId,
              thinkingLevel: primaryModel?.thinkingLevels.includes(bot.thinkingLevel)
                ? bot.thinkingLevel
                : "",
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
    onRemoved();
    notify(
      current && !next
        ? `Removed ${provider.name}. ${names} ${editable.length === 1 ? "has" : "have"} no model now.`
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
      disabled={current && !models.data}
      error={remove.error ?? replace.error ?? (current ? models.error : null)}
    >
      {readOnly.length ? (
        <Note tone="warn">
          {readOnly.map((bot) => bot.name).join(", ")} has read-only settings. Models from this provider will
          stop working. Choose another model in the session.
        </Note>
      ) : null}
      {remove.isSuccess && replace.isError ? (
        <Note tone="warn">The provider is removed. Some bot models did not change; try again.</Note>
      ) : null}
      {current ? (
        <div className="flex flex-col gap-3 rounded-md bg-orange-tint p-3">
          <p className="text-sm font-medium text-foreground">
            {names} {editable.length === 1 ? "uses" : "use"} this provider now.
          </p>
          <Field
            label={editable.length === 1 ? "After removal, the bot uses" : "After removal, these bots use"}
          >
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
                    {m.groupRuntime ? `${m.groupRuntime} group` : m.provider} · {m.name}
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
