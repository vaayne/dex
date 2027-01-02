import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createProject, updateBot } from "../src/api/generated/sdk.gen";

test("Session settings show the inherited working directory on desktop and phone", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await updateBot({
    client,
    path: { botId: "default" },
    body: { name: "Dex", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data } = await createProject({
    client,
    body: { name: "Atlas", workdir: { runnerId: "local", path: "/tmp" } },
    throwOnError: true,
  });

  await app.open("/b/coordinator/s/" + data.mainSessionId);
  await screen.getByRole("textbox", "Message Atlas").fill("Draft");
  const button = (name: string) => screen.getByRole("button", name, { exact: true });
  const settings = button("Session settings");

  if (await settings.isVisible()) await settings.click();
  await button("Session location").click();
  await expect(screen.getByRole("region", "Working directory")).toBeVisible();
  await expect(button("Reset path")).toBeVisible();
  await app.screenshot("desktop");
  await browser.setViewport({ width: 390, height: 844 });
  await expect(screen.getByRole("dialog", "Session location")).toBeVisible();
  await expect(button("Reset path")).toBeVisible();
  expect(await browser.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await app.screenshot("phone");
  const path = screen.getByRole("textbox", "Directory path");
  await path.fill("/var/tmp");
  await button("Reset path").tap();
  await expect(path).toHaveValue("");
  await expect(screen.getByText("Local · /tmp", { exact: true })).toBeVisible();

  // Keep a custom directory while using the default Runner.
  await path.fill("/var/tmp");
  await button("Apply").tap();
  await expect(screen.getByRole("dialog", "Session location")).toBeHidden();

  if (await settings.isVisible()) await settings.click();
  await button("Session location").click();
  await expect(screen.getByRole("textbox", "Directory path")).toHaveValue("/var/tmp");
  await expect(screen.getByText("Local · /var/tmp", { exact: true })).toBeVisible();
});
