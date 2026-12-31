import { test } from "@e2e-dev/web";
import { expect } from "e2e";

test("Late channel list preserves the first edit", async ({ app, browser, screen }) => {
  await app.open("/b/default/bot#channels");
  const url = new URL("/api/channels", await browser.url()).href;
  const release = Promise.withResolvers<void>();
  let held = false;
  await browser.route(url, async (route) => {
    if (route.request.method === "GET") {
      const response = await route.fetch();
      const body = await response.body();
      held = true;
      await release.promise;

      return route.fulfill({ status: response.status, headers: response.headers, body });
    }

    return route.continue();
  });

  try {
    await screen.getByRole("button", "Add Feishu / Lark").click();
    await screen.getByText("Use an existing app").click();
    const input = screen.getByLabel("App ID", { exact: true });
    await input.fill("fixture-start");
    await expect.poll(() => held).toBe(true);

    // Navigation can cancel the list request. Wait through the next real resource refresh.
    const delivered = browser.waitForResponse(
      new URL(await browser.url()).href.replace("/channels/", "/api/channels/"),
    );

    release.resolve();
    expect((await delivered).status).toBe(200);
    await expect(screen.getByRole("combobox", "Send messages to")).toBeEnabled();
    await expect(input).toHaveValue("fixture-start", { timeout: 2000 });
  } finally {
    release.resolve();
  }
});
