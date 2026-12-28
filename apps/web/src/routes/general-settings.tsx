import { useState } from "react";
import { useQuery, useMutation } from "@tanstack/react-query";
import {
  getHealthOptions,
  getSettingsOptions,
  getSettingsQueryKey,
  setQuietHoursMutation,
  listOwnedResourcesOptions,
  setResourceSharingMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { createRecoveryCode, deleteSession, setContextWindow } from "../api/generated/sdk.gen";
import { useBotSettings } from "../lib/bot-scope";
import { hasNativeBridge, playHaptic } from "../lib/native-host";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { queryClient } from "../lib/queries";
import type { QuietHours } from "../api/generated/types.gen";
import { ContextWindowRow } from "../components/context-window";
import { clearSessionData } from "../lib/session";
import { Field, Input } from "../components/form";
import { Button } from "../components/ui/button";
import { Failure, Loading } from "../components/feedback";
import { ModelSettings } from "../components/model-settings";
import { Panel, Section, SettingRow } from "../components/page";
import { SettingsPage } from "../components/settings-switcher";
import { AppearanceSegments } from "../components/theme";
import { WorkspaceSettings } from "../components/workspace-settings";
import { Switch } from "../components/ui/switch";

export function GeneralSettingsPage() {
  const health = useQuery(getHealthOptions());
  const chatWidth = useChatWidth();
  const wide = chatWidth === "wide";

  return (
    <SettingsPage page="/settings/general" title="General">
      <Section title="Appearance">
        <Panel>
          <div className="flex flex-col gap-3 p-4">
            <AppearanceSegments />
          </div>
          <div className="hidden lg:block">
            <SettingRow
              label="Wide reading width"
              htmlFor="wide-reading-width"
              hintId="wide-reading-width-hint"
              hint="760px → 1280px"
            >
              <Switch
                id="wide-reading-width"
                aria-describedby="wide-reading-width-hint"
                checked={wide}
                onCheckedChange={() => {
                  playHaptic("light");
                  toggleChatWidth();
                }}
              />
            </SettingRow>
          </div>
        </Panel>
      </Section>
      {hasNativeBridge() ? <WorkspaceSettings /> : null}
      {health.data?.manageUsers !== undefined ? (
        <>
          <AccountSettings />
          <AccountPreferences />
          <SharingSettings />
        </>
      ) : health.isSuccess ? (
        <LegacyBotDefaults />
      ) : null}
    </SettingsPage>
  );
}

function LegacyBotDefaults() {
  const settings = useBotSettings("default");

  return settings.isPending ? (
    <Loading />
  ) : settings.isError ? (
    <Failure title="Could not load settings" error={settings.error} retry={() => void settings.refetch()} />
  ) : (
    <Section title="Bot defaults" caption="Only new Bots inherit these models and workdir.">
      <Panel>
        <ModelSettings settings={settings.data} global />
      </Panel>
    </Section>
  );
}

function AccountPreferences() {
  const settings = useQuery(getSettingsOptions());

  if (settings.isError) return <Failure title="Could not load preferences" error={settings.error} />;

  if (!settings.data) return <Loading />;

  const quiet = settings.data.quietHours;

  return (
    <Section title="Personal preferences">
      <Panel>
        <ContextWindowRow
          global
          value={settings.data.contextWindow}
          cli={false}
          save={async (contextWindow) => {
            await setContextWindow({ body: { contextWindow }, throwOnError: true });
            await queryClient.invalidateQueries({ queryKey: getSettingsQueryKey() });
          }}
        />
        <QuietHoursForm key={JSON.stringify(quiet)} saved={quiet} />
      </Panel>
    </Section>
  );
}

function QuietHoursForm({ saved }: { saved: QuietHours }) {
  const [values, setValues] = useState(saved);
  const defaultTimezone = new Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

  const save = useMutation({
    ...setQuietHoursMutation(),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: getSettingsQueryKey() }),
  });

  const changed =
    values.start !== saved.start || values.end !== saved.end || values.timezone !== saved.timezone;

  return (
    <form
      className="space-y-3 border-t border-border p-4"
      onSubmit={(event) => {
        event.preventDefault();

        if (!save.isPending && changed) {
          save.mutate({ body: { ...values, timezone: values.timezone.trim() || defaultTimezone } });
        }
      }}
    >
      <h3 className="text-sm font-medium">Quiet hours</h3>
      <p className="text-xs text-muted-foreground">Clear both times to turn off quiet hours.</p>
      <div className="grid gap-3 sm:grid-cols-3">
        <Field label="Start">
          {(ids) => (
            <Input
              {...ids}
              type="time"
              value={values.start}
              onChange={(event) => setValues({ ...values, start: event.target.value })}
            />
          )}
        </Field>
        <Field label="End">
          {(ids) => (
            <Input
              {...ids}
              type="time"
              value={values.end}
              onChange={(event) => setValues({ ...values, end: event.target.value })}
            />
          )}
        </Field>
        <Field label="Time zone">
          {(ids) => (
            <Input
              {...ids}
              value={values.timezone}
              placeholder={defaultTimezone}
              onChange={(event) => setValues({ ...values, timezone: event.target.value })}
            />
          )}
        </Field>
      </div>
      <Button type="submit" variant="secondary" disabled={!changed || save.isPending}>
        Save quiet hours
      </Button>
      {save.isError ? <Failure title="Could not save quiet hours" error={save.error} /> : null}
    </form>
  );
}

function AccountSettings() {
  const [code, setCode] = useState("");

  const create = useMutation({
    gcTime: 0,
    mutationFn: async () => {
      const { data } = await createRecoveryCode({ throwOnError: true });

      setCode(data.recoveryCode);
    },
  });

  const signOut = useMutation({
    mutationFn: () => deleteSession({ throwOnError: true }),
    onSuccess: () => {
      clearSessionData();
      window.location.reload();
    },
  });

  return (
    <Section title="Account">
      <Panel>
        <SettingRow label="Account recovery" hint="A new recovery code replaces the previous code." first>
          <Button variant="secondary" disabled={create.isPending} onClick={() => create.mutate()}>
            Create recovery code
          </Button>
        </SettingRow>
        {code && (
          <div className="space-y-3 border-t border-border p-4">
            <Field label="Recovery code" hint="Save this code before you leave this page.">
              {({ id, describedBy }) => (
                <Input
                  id={id}
                  aria-describedby={describedBy}
                  autoComplete="off"
                  value={code}
                  readOnly
                  onFocus={(event) => event.currentTarget.select()}
                />
              )}
            </Field>
            <Button variant="ghost" onClick={() => setCode("")}>
              Done
            </Button>
          </div>
        )}
        <SettingRow label="This device">
          <Button variant="secondary" disabled={signOut.isPending} onClick={() => signOut.mutate()}>
            Sign out
          </Button>
        </SettingRow>
      </Panel>
      {create.isError ? <Failure title="Could not create a recovery code" error={create.error} /> : null}
      {signOut.isError ? <Failure title="Could not sign out" error={signOut.error} /> : null}
    </Section>
  );
}

function SharingSettings() {
  const resources = useQuery({ ...listOwnedResourcesOptions(), gcTime: 0 });

  const sharing = useMutation({
    ...setResourceSharingMutation(),
    onSuccess: async () => {
      await resources.refetch();
    },
  });

  if (resources.isPending) return <Loading />;

  if (resources.isError)
    return (
      <Failure
        title="Could not load sharing settings"
        error={resources.error}
        retry={() => void resources.refetch()}
      />
    );

  return (
    <Section
      title="Sharing"
      caption="Allow an administrator to assign access. Turning sharing off revokes all grants."
    >
      <Panel>
        {resources.data.resources.map((resource, i) => (
          <SettingRow
            key={resource.kind + ":" + resource.id}
            label={resource.name}
            hint={resource.kind}
            inline
            first={i === 0}
          >
            <Switch
              aria-label={"Share " + resource.name}
              checked={resource.shareable}
              disabled={sharing.isPending}
              onCheckedChange={(shareable) =>
                sharing.mutate({ body: { id: resource.id, kind: resource.kind, shareable } })
              }
            />
          </SettingRow>
        ))}
      </Panel>
      {sharing.isError ? <Failure title="Could not change sharing" error={sharing.error} /> : null}
    </Section>
  );
}
