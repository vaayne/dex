import { GlobalToolModelSettings } from "../components/tool-model-settings";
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
      {settings.isPending ? (
        <Loading />
      ) : settings.isError ? (
        <Failure
          title="Could not load settings"
          error={settings.error}
          retry={() => void settings.refetch()}
        />
      ) : (
        <Section title="Bot defaults" caption="Only new Bots inherit these models.">
          <Panel>
            <ModelSettings settings={settings.data} global />
          </Panel>
        </Section>
      )}
      <GlobalToolModelSettings />
    </SettingsPage>
  );
}
