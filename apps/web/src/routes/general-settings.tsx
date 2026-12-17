import { useContext } from "react";
import { useBotSettings } from "../lib/bot-scope";
import { isEmbeddedNativeWeb } from "../lib/native-host";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { Failure, Loading } from "../components/feedback";
import { ModelSettings } from "../components/model-settings";
import { Panel, Section, ShellContext } from "../components/page";
import { SettingsPage } from "../components/settings-switcher";
import { AppearanceSegments } from "../components/theme";
import { WorkspaceSettings } from "../components/workspace-settings";
import { Switch } from "../components/ui/switch";

export function GeneralSettingsPage() {
  const settings = useBotSettings("default");
  const { nativeMobileTabs } = useContext(ShellContext);
  const chatWidth = useChatWidth();
  const wide = chatWidth === "wide";

  return (
    <SettingsPage
      page="/settings/general"
      title="General"
      description="Manage workspace preferences and defaults for bots."
    >
      {!nativeMobileTabs ? (
        <Section title="Appearance">
          <div className="flex flex-col items-start gap-4">
            <AppearanceSegments />
            <Panel className="hidden w-full lg:block">
              <div className="flex items-center justify-between gap-4 px-4 py-3.5">
                <div className="min-w-0 flex-1">
                  <label htmlFor="wide-reading-width" className="text-sm font-medium text-foreground">
                    Wide reading width
                  </label>
                  <p id="wide-reading-width-hint" className="mt-0.5 text-xs text-muted-foreground">
                    Expand the desktop chat column from 760px to 1280px.
                  </p>
                </div>
                <Switch
                  id="wide-reading-width"
                  aria-describedby="wide-reading-width-hint"
                  checked={wide}
                  onCheckedChange={toggleChatWidth}
                />
              </div>
            </Panel>
          </div>
        </Section>
      ) : null}
      {isEmbeddedNativeWeb() ? <WorkspaceSettings /> : null}
      {settings.isPending ? (
        <Loading />
      ) : settings.isError ? (
        <Failure
          title="Could not load settings"
          error={settings.error}
          retry={() => void settings.refetch()}
        />
      ) : (
        <Section
          title="Bot defaults"
          caption="New bots copy the default bot’s models and workdir. Existing bots keep their own settings."
        >
          <Panel>
            <ModelSettings settings={settings.data} global />
          </Panel>
        </Section>
      )}
    </SettingsPage>
  );
}
