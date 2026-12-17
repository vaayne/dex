import { useContext } from "react";
import { useBotSettings } from "../lib/bot-scope";
import { PhoneQuota, QuotaButton } from "../components/provider-quota";
import { isEmbeddedNativeWeb } from "../lib/native-host";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { Failure, Loading } from "../components/feedback";
import { ModelSettings } from "../components/model-settings";
import { Panel, Section, SettingRow, ShellContext } from "../components/page";
import { SettingsPage } from "../components/settings-switcher";
import { ThemeSelect } from "../components/theme";
import { WorkspaceSettings } from "../components/workspace-settings";
import { Switch } from "../components/ui/switch";

export function GeneralSettingsPage() {
  const settings = useBotSettings("default");
  const phoneQuota = useContext(PhoneQuota);
  const { nativeMobileTabs } = useContext(ShellContext);
  const chatWidth = useChatWidth();
  const wide = chatWidth === "wide";

  return (
    <SettingsPage page="/settings/general" title="General">
      {phoneQuota ? <QuotaButton /> : null}
      {!nativeMobileTabs ? (
        <Section title="Appearance">
          <Panel>
            <SettingRow
              first
              label="Theme"
              htmlFor="theme"
              hint="Follow the system, or always use light or dark."
            >
              <ThemeSelect id="theme" className="w-full rounded-md sm:w-[220px]" />
            </SettingRow>
            <div className="hidden lg:block">
              <SettingRow
                label="Wide reading width"
                htmlFor="wide-reading-width"
                hintId="wide-reading-width-hint"
                hint="Expand the desktop chat column from 760px to 1280px."
              >
                <Switch
                  id="wide-reading-width"
                  aria-describedby="wide-reading-width-hint"
                  checked={wide}
                  onCheckedChange={toggleChatWidth}
                />
              </SettingRow>
            </div>
          </Panel>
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
