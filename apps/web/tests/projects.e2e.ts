import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { updateBot } from "../src/api/generated/sdk.gen";

test("Project Main keeps a draft separate from another Project and Dex", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await updateBot({
    client,
    path: { botId: "default" },
    body: { name: "Dex", provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });
  const projects = screen.getByRole("navigation", "Projects", { exact: true });
  const bots = screen.getByRole("navigation", "Bots", { exact: true });

  async function create(name: string) {
    await projects.getByRole("button", "New project").tap();
    const dialog = screen.getByRole("dialog", "Create project");
    await dialog.getByLabel("Project name").fill(name);
    await dialog.getByRole("button", "Create project").tap();
    await expect(browser).toHaveURL(/\/b\/coordinator\/s\/\d+$/);
    const box = screen.getByRole("textbox", "Message Coordinator");
    await box.fill(name + " message");
    await box.press("Enter");
    await expect(screen.getByText("echo: " + name + " message", { exact: true })).toBeVisible();
    await box.fill(name + " draft");

    return new URL(await browser.url()).pathname;
  }

  const first = await create("Dex");
  await create("Beta");
  await bots.getByRole("link", /^Dex(?:,|$)/).tap();
  await expect(screen.getByRole("textbox", "Message Dex")).toHaveValue("");
  await browser.locator(`#desktop-sidebar nav[aria-label="Projects"] a[href="${first}"]`).tap();
  await expect(screen.getByRole("textbox", "Message Coordinator")).toHaveValue("Dex draft");
  await expect(screen.getByText("echo: Beta message", { exact: true })).not.toBeVisible();
});
