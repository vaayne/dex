import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createServer } from "node:http";
import { createClient } from "../src/api/generated/client";
import { deleteProvider } from "../src/api/generated/sdk.gen";

test("the owner retries a saved API provider in the same form", async ({ app, browser, screen }) => {
  // Given a model service that starts responding after the first save.
  let ready = false;

  let receivedKey = false;

  const service = createServer((request, response) => {
    receivedKey ||= !!request.headers.authorization;
    response.writeHead(ready ? 200 : 503, { "content-type": "application/json" });
    response.end(JSON.stringify(ready ? { data: [{ id: "local-model" }] } : { error: "Unavailable" }));
  });

  await new Promise<void>((resolve) => service.listen(0, "127.0.0.1", resolve));
  const address = service.address();

  if (!(address instanceof Object)) throw new Error("Missing model service address");
  const providerId = `quick-http-${Date.now()}`;
  await browser.setViewport({ width: 390, height: 852 });
  await app.open("/settings/providers");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  try {
    await screen.getByRole("button", "Add provider").click();
    await screen.getByRole("button", "Generic").click();
    const add = screen.getByRole("dialog", "Connect Generic");
    await add.getByLabel("API Base", { exact: true }).fill("http://127.0.0.1:1234/v1");
    await add.getByLabel("API Key", { exact: true }).fill("test-key");
    await add.getByLabel("API Base", { exact: true }).fill(`http://127.0.0.1:${address.port}/v1`);
    await add.getByRole("button", "Advanced").click();
    await add.getByLabel("Name", { exact: true }).fill(providerId);

    // When the connection is saved and listing fails, the same form offers Retry.
    await add.getByRole("button", "Save provider").click();
    const edit = screen.getByRole("dialog", `Edit ${providerId}`);
    await expect(edit.getByText("Listing failed", { exact: true })).toBeVisible();
    await expect(edit.getByLabel("Name", { exact: true })).toHaveValue(providerId);
    ready = true;
    await edit.getByRole("button", "Retry", { exact: true }).click();

    // Then the connection shows its model count and loses the failure alert.
    await expect(edit).toHaveCount(0);
    expect(receivedKey).toBe(false);
    await expect(screen.getByRole("button", `Edit ${providerId}`)).toContainText("API · 1 model");
    await expect(screen.getByText("Listing failed", { exact: true })).toHaveCount(0);
  } finally {
    await deleteProvider({ client, path: { providerId } });
    service.close();
  }
});

test("the owner switches API endpoints and types without carrying a key", async ({ app, screen }) => {
  // Given a new API connection.
  await app.open("/settings/providers");
  await screen.getByRole("button", "Add provider").click();
  const drawer = screen.getByRole("dialog");

  await Promise.all(
    ["OpenAI", "Anthropic", "DeepSeek", "OpenRouter", "Generic"].map((name) =>
      expect(drawer.getByRole("button", name, { exact: true })).toBeVisible(),
    ),
  );

  await drawer.getByRole("button", "Generic").click();
  await expect(drawer.getByRole("button", "Change provider")).toBeVisible();
  const key = drawer.getByLabel("API Key", { exact: true });
  const base = drawer.getByLabel("API Base", { exact: true });
  await base.fill("http://127.0.0.1:1234/v1");
  await key.fill("test-key");

  // When the owner switches to CLI, the API form closes.
  await drawer.getByRole("button", "CLI", { exact: true }).click();
  await expect(key).toHaveCount(0);
  await drawer.getByRole("button", "API", { exact: true }).click();

  // Then a common API provider still requires a new key.
  await drawer.getByRole("button", "OpenAI", { exact: true }).click();
  await drawer.getByRole("button", "Save provider").click();
  await expect(drawer.getByText("Enter an API key.")).toBeVisible();
});

test("the owner saves exact model IDs for a built-in provider", async ({ app, browser, screen }) => {
  await app.open("/settings/providers");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  try {
    await screen.getByRole("button", "Add provider", { exact: true }).click();
    const library = screen.getByRole("dialog", "Add provider");
    await library.getByRole("button", "Anthropic", { exact: true }).click();
    const form = screen.getByRole("dialog", "Connect Anthropic");
    await form.getByLabel("API Key", { exact: true }).fill("test-key");
    await form.getByRole("button", "Save provider").click();
    // The offline server keeps the saved provider open for manual entry.
    const edit = screen.getByRole("dialog", "Edit Anthropic");
    await expect(edit.getByText("Listing failed", { exact: true })).toBeVisible();
    const ids = screen.getByLabel("Model IDs", { exact: true });
    await expect(ids).toHaveValue("");
    await ids.fill("alpha, beta");
    await screen.getByRole("button", "Save changes").click();
    await screen.getByRole("button", "Edit Anthropic").click();
    await expect(screen.getByRole("button", "Replace key")).toBeVisible();
    await screen.getByRole("button", "Advanced").click();
    await expect(ids).toHaveValue("alpha, beta");
  } finally {
    await deleteProvider({ client, path: { providerId: "anthropic" } });
  }
});
