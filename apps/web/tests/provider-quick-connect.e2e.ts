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
  await expect(drawer.getByText("Enter a key for this connection.")).toBeVisible();
});

test("the owner saves offline directory models and a manual model ID", async ({ app, browser, screen }) => {
  await app.open("/settings/providers");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  try {
    await screen.getByRole("button", "Add provider", { exact: true }).click();
    const library = screen.getByRole("dialog", "Add provider");
    await library.getByRole("searchbox", "Search providers").fill("deepseek");
    await library.getByRole("button", "DeepSeek", { exact: true }).click();
    const form = screen.getByRole("dialog", "Connect DeepSeek");
    await expect(form.getByLabel("API Base", { exact: true })).toHaveValue("https://api.deepseek.com");
    await form.getByLabel("API Key", { exact: true }).fill("test-key");
    await expect(form.getByRole("checkbox", "All models Includes new ones")).toBeVisible();
    await form.getByRole("checkbox", "All models Includes new ones").click();
    await form.getByLabel("Filter or add a model ID").fill("manual-private-id");
    await form.getByRole("button", "Add", { exact: true }).click();
    await form.getByRole("button", "Save provider").click();
    await screen.getByRole("button", "Edit DeepSeek").click();
    const edit = screen.getByRole("dialog", "Edit DeepSeek");
    await expect(edit.getByRole("checkbox", "manual-private-id")).toBeVisible();
    await expect(edit.getByRole("button", "Replace key")).toBeVisible();
    await edit.getByRole("button", "Advanced").click();
    const protocol = edit.getByLabel("Protocol", { exact: true });
    await expect(protocol).toHaveValue("auto");
    await protocol.selectOption({ value: "openai-completions" });
    await edit.getByRole("button", "Save changes").click();
    await screen.getByRole("button", "Edit DeepSeek").click();
    await edit.getByRole("button", "Advanced").click();
    await expect(protocol).toHaveValue("openai-completions");
  } finally {
    await deleteProvider({ client, path: { providerId: "deepseek-connection" } });
  }
});

test("the owner can connect xAI and Cerebras and find unsupported Google", async ({ app, screen }) => {
  await app.open("/settings/providers");
  await screen.getByRole("button", "Add provider").click();
  const search = screen.getByRole("searchbox", "Search providers");

  await search.fill("xai");
  await screen.getByRole("button", "SpaceXSI", { exact: true }).click();
  await expect(screen.getByLabel("API Base", { exact: true })).toHaveValue("https://api.x.ai/v1");
  await screen.getByRole("button", "Advanced").click();
  await expect(screen.getByLabel("Protocol", { exact: true })).toHaveValue("auto");
  await screen.getByLabel("Protocol", { exact: true }).selectOption({ value: "openai-responses" });
  await expect(screen.getByLabel("Protocol", { exact: true })).toHaveValue("openai-responses");

  await screen.getByRole("button", "Change provider").click();
  await search.fill("cerebras");
  await screen.getByRole("button", "Cerebras", { exact: true }).click();
  await expect(screen.getByLabel("API Base", { exact: true })).toHaveValue("https://api.cerebras.ai/v1");
  await screen.getByRole("button", "Advanced").click();
  await expect(screen.getByLabel("Protocol", { exact: true })).toHaveValue("auto");

  await screen.getByRole("button", "Change provider").click();
  await search.fill("google");
  await expect(screen.getByRole("button", "Google, unsupported protocol", { exact: true })).toBeDisabled();
});
