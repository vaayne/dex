import { Vault } from "../components/vault";
import { Runners } from "../components/runners";
import { OnePasswordSettings } from "../components/one-password";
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

export function SharedSecretsPage() {
  return (
    <SettingsPage
      page="/settings/secrets"
      title="Secrets"
      description="Manage shared Vault secrets and 1Password. Set values for one bot in its own Secrets page."
    >
      <Vault target={{ scope: "dex" }} />
      <OnePasswordSettings />
    </SettingsPage>
  );
}
