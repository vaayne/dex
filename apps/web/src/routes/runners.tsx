import { Runners } from "../components/runners";
import { SettingsPage } from "../components/settings-switcher";

export function RunnersPage() {
  return (
    <SettingsPage
      page="/settings/runners"
      title="Runners"
      description="Choose where bots run tools: locally, on a machine, or in a sandbox."
    >
      <Runners />
    </SettingsPage>
  );
}
