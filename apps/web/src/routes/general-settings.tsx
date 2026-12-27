import { useQuery, useMutation } from "@tanstack/react-query";
import {
  getHealthOptions,
  listOwnedResourcesOptions,
  setResourceSharingMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { useBotSettings } from "../lib/bot-scope";
import { hasNativeBridge, playHaptic } from "../lib/native-host";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { Failure, Loading } from "../components/feedback";
import { ModelSettings } from "../components/model-settings";
import { Panel, Section, SettingRow } from "../components/page";
import { SettingsPage } from "../components/settings-switcher";
import { AppearanceSegments } from "../components/theme";
import { WorkspaceSettings } from "../components/workspace-settings";
import { Switch } from "../components/ui/switch";

export function GeneralSettingsPage() {
  const settings = useBotSettings("default");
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
        <SharingSettings />
      ) : settings.isPending ? (
        <Loading />
      ) : settings.isError ? (
        <Failure
          title="Could not load settings"
          error={settings.error}
          retry={() => void settings.refetch()}
        />
      ) : (
        <Section title="Bot defaults" caption="Only new Bots inherit these models and workdir.">
          <Panel>
            <ModelSettings settings={settings.data} global />
          </Panel>
        </Section>
      )}
    </SettingsPage>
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
