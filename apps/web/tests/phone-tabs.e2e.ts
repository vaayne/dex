import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createProject, updateBot } from "../src/api/generated/sdk.gen";

test("phone tabs keep the Dex bot and Dex project drafts separate", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexShell/2 DexNativeNav/1 DexPhoneChats/1",
    });
    Object.assign(window, { __dexHostToken: "phone-tabs", dexHost: { postMessage() {} } });
  });
  await app.open("/");
  await expect(browser).toHaveURL("/bots");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await updateBot({
    client,
    path: { botId: "default" },
    body: { name: "Dex", provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });

  await Promise.all(
    Array.from({ length: 18 }, (_, i) =>
      createProject({ client, body: { name: `Dex fixture ${i}` }, throwOnError: true }),
    ),
  );

  const { data: project } = await createProject({ client, body: { name: "Dex" }, throwOnError: true });

  const navigate = async (path: string) => {
    await browser.evaluate(
      (detail) => window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail })),
      path,
    );
    await expect(browser).toHaveURL(path);
  };

  const back = () => browser.evaluate(() => window.dispatchEvent(new CustomEvent("dex-native-back")));
  await navigate("/projects");
  const search = screen.getByLabel("Search projects");
  await search.fill("Dex");

  const link = browser.locator(
    `nav[aria-label="Projects"] a[href="/b/coordinator/s/${project.mainSessionId}"]`,
  );

  await expect(link).toBeVisible();

  const projectY = () =>
    browser.evaluate(
      () => document.querySelector('nav[aria-label="Projects"] a:last-of-type')?.getBoundingClientRect().top,
    );

  expect(await projectY()).toBeGreaterThan(844);
  await browser.evaluate(() =>
    document.querySelector('nav[aria-label="Projects"] a:last-of-type')?.scrollIntoView(),
  );
  const before = await projectY();
  expect(before).toBeLessThan(844);
  await link.tap();
  await expect(browser).toHaveURL(`/b/coordinator/s/${project.mainSessionId}`);
  const coordinator = screen.getByRole("textbox", "Message Coordinator");
  await coordinator.fill("Project draft");
  await back();
  await expect(browser).toHaveURL("/projects");
  await expect(search).toHaveValue("Dex");
  await navigate("/board");
  await expect(screen.getByRole("button", "New task")).toHaveCount(1);
  await navigate("/bots");
  await navigate("/b/default");
  const direct = screen.getByRole("textbox", "Message Dex");
  await expect(direct).toHaveValue("");
  await direct.fill("Bot draft");
  await back();
  await expect(browser).toHaveURL("/bots");
  await navigate("/projects");
  await expect(search).toHaveValue("Dex");
  await expect.poll(projectY).toBe(before);
  await link.tap();
  await expect(coordinator).toHaveValue("Project draft");
  await back();
  await expect(browser).toHaveURL("/projects");
  await navigate("/bots");
  await navigate("/b/default");
  await expect(direct).toHaveValue("Bot draft");
});
