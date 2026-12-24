import { test } from "@e2e-dev/web";
import { expect } from "e2e";

test("saves, searches, replaces, and deletes a write-only shared secret", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/settings/secrets");
  await expect(browser).toHaveURL("/integrations?section=secrets");
  const tabs = screen.getByRole("group", "Integration section");
  await expect(tabs.getByRole("button")).toHaveCount(4);
  await tabs.getByRole("button", "Tools").tap();
  await expect(browser).toHaveURL("/integrations?section=tools");
  await expect(screen.getByRole("heading", "Tools", { exact: true })).toBeVisible();
  await tabs.getByRole("button", "Secrets").tap();
  await expect(browser).toHaveURL("/integrations?section=secrets");
  await expect(screen.getByRole("heading", "1Password", { exact: true })).toBeVisible();
  await expect(screen.getByRole("heading", "Tools", { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("heading", "Configuration", { exact: true })).toHaveCount(0);
  const name = `VAULT_BROWSER_${Date.now()}`;
  const value = "vault-browser-fixture-value";
  const replacedValue = "vault-browser-replaced-value";
  const endpoint = new URL("/api/bots/default/vault", await browser.url());

  try {
    await screen.getByRole("button", "Add secret", { exact: true }).tap();
    const addDialog = screen.getByRole("dialog", "Add shared secret");
    await addDialog.getByLabel("Secret name").fill(name);
    await addDialog.getByLabel("Secret value").fill(value);
    await addDialog.getByRole("button", "Save secret", { exact: true }).tap();
    await expect(addDialog).toHaveCount(0);
    await expect(screen.getByText(`vault:${name}`)).toBeVisible();

    // Filter by name in the workbench search box.
    const search = screen.getByLabel("Search secrets");
    await search.fill("NO_SUCH_SECRET_NAME");
    await expect(screen.getByText(`vault:${name}`)).toHaveCount(0);
    await search.fill(name);
    await expect(screen.getByText(`vault:${name}`)).toBeVisible();

    // Replace the secret through the write-only dialog without exposing stored ciphertext.
    await screen.getByRole("button", `Replace ${name}`).tap();
    const replaceDialog = screen.getByRole("dialog", `Replace vault:${name}`);
    await replaceDialog.getByLabel("New secret value").fill(replacedValue);
    await replaceDialog.getByRole("button", "Replace secret", { exact: true }).tap();
    await expect(replaceDialog).toHaveCount(0);

    const response = await fetch(endpoint);
    const body = await response.text();

    if (!response.ok || !body.includes(name) || body.includes(value) || body.includes(replacedValue)) {
      throw new Error("The vault API must return only secret metadata");
    }

    // Delete requires confirmation and removes the secret from the list.
    await screen.getByRole("button", `Delete ${name}`).tap();
    const confirmDialog = screen.getByRole("dialog", `Delete vault:${name}`);
    await confirmDialog.getByRole("button", "Delete secret", { exact: true }).tap();
    await expect(screen.getByText(`vault:${name}`)).toHaveCount(0);
  } finally {
    endpoint.search = new URLSearchParams({ scope: "dex", name }).toString();
    await fetch(endpoint, { method: "DELETE" });
  }
});
