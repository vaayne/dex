import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createServer } from "node:http";
import { createClient } from "../src/api/generated/client";
import { deleteProvider } from "../src/api/generated/sdk.gen";

test("the owner retries a saved Quick Connect provider in the same drawer", async ({
  app,
  browser,
  screen,
}) => {
  // Given a model service that starts responding after the first save.
  let ready = false;

  const service = createServer((_request, response) => {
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
    await screen.getByRole("region", "Quick Connect").getByRole("button", "Custom HTTP").click();
    const add = screen.getByRole("dialog", "Connect Custom HTTP");
    await add.getByRole("button", "Ollama", { exact: true }).click();
    await expect(add.getByLabel("Base URL", { exact: true })).toHaveValue("http://127.0.0.1:11434/v1");
    await add.getByLabel("Name", { exact: true }).fill(providerId);
    await add.getByLabel("Base URL", { exact: true }).fill(`http://127.0.0.1:${address.port}/v1`);

    // When the connection is saved and listing fails, the same form offers Retry.
    await add.getByRole("button", "Save provider").click();
    const edit = screen.getByRole("dialog", `Edit ${providerId}`);
    await expect(edit.getByText("Listing failed", { exact: true })).toBeVisible();
    await expect(edit.getByLabel("Name", { exact: true })).toHaveValue(providerId);
    ready = true;
    await edit.getByRole("button", "Retry", { exact: true }).click();

    // Then the connection shows its model count and loses the failure alert.
    await expect(edit).toHaveCount(0);
    await expect(screen.getByRole("button", `Edit ${providerId}`)).toContainText("API · 1 model");
    await expect(screen.getByText("Listing failed", { exact: true })).toHaveCount(0);
  } finally {
    await deleteProvider({ client, path: { providerId } });
    service.close();
  }
});

test("the owner filters the provider library and opens a connection form", async ({
  app,
  browser,
  screen,
}) => {
  // Given the provider library in the desktop drawer.
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/settings/providers");
  await screen.getByRole("button", "Add provider", { exact: true }).click();

  const library = screen.getByRole("dialog", "Add provider");
  const search = library.getByRole("searchbox", "Search providers or Runners");

  // When the owner searches for a custom connection and selects the result.
  await search.fill("Custom HTTP");
  await expect(library.getByRole("button", "Anthropic", { exact: true })).toHaveCount(0);
  await library.getByRole("button", "Custom HTTP", { exact: true }).click();

  // Then the drawer shows the matching setup form and can return to the library.
  const connection = screen.getByRole("dialog", "Connect Custom HTTP");
  await expect(connection.getByLabel("Base URL", { exact: true })).toBeVisible();
  await connection.getByRole("button", "All providers").click();
  await expect(search).toBeVisible();
});

test("the owner saves exact model IDs for a built-in provider", async ({ app, browser, screen }) => {
  await app.open("/settings/providers");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  try {
    await screen.getByRole("button", "Add provider", { exact: true }).click();
    const library = screen.getByRole("dialog", "Add provider");
    await library.getByRole("searchbox", "Search providers or Runners").fill("Anthropic");
    await library.getByRole("button", "Anthropic", { exact: true }).click();
    const form = screen.getByRole("dialog", "Connect Anthropic");
    await form.getByLabel("API key", { exact: true }).fill("test-key");
    await form.getByRole("button", "Save provider").click();
    // The offline server keeps the saved provider open for manual entry.
    const edit = screen.getByRole("dialog", "Edit Anthropic");
    await expect(edit.getByText("Listing failed", { exact: true })).toBeVisible();
    const ids = screen.getByLabel("Model IDs", { exact: true });
    await expect(ids).toHaveValue("");
    await ids.fill("alpha, beta");
    await screen.getByRole("button", "Save changes").click();
    await screen.getByRole("button", "Edit Anthropic").click();
    await expect(ids).toHaveValue("alpha, beta");
  } finally {
    await deleteProvider({ client, path: { providerId: "anthropic" } });
  }
});
