import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createBot, createBotSession, sendMessage } from "../src/api/generated/sdk.gen";

for (const shortcut of ["Meta+j", "Control+j", "Meta+k", "Control+k"]) {
  test(`${shortcut} moves through filtered sessions and restores focus on Escape`, async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/b/default");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const term = randomUUID().slice(0, 12);

    const { data: bot } = await createBot({
      client,
      body: { name: "Keys" + randomUUID().slice(0, 6), provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    async function seed(text: string) {
      const { data } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
      await sendMessage({
        client,
        path: { botId: bot.id, sessionId: data.id },
        body: { id: randomUUID(), text },
        throwOnError: true,
      });

      return data.id;
    }

    const first = await seed(term + "A");
    const second = await seed(term + "B");

    if (shortcut === "Meta+j") {
      for (let i = 0; i < 15; i++) {
        // eslint-disable-next-line no-await-in-loop -- each session needs a message before the next creation
        await seed("long" + i);
      }
    }

    await app.open(`/b/${bot.id}`);
    const opener = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });

    const input = shortcut.endsWith("j")
      ? screen.getByRole("textbox", "Search sessions")
      : screen.getByRole("combobox", "Search bots and sessions");

    await opener.click();

    if (shortcut === "Control+j") {
      await screen.getByRole("button", { name: /^Switch session:/ }).hover();
      await expect(input).toBeVisible();
    }

    await browser.keyboard.press(shortcut);
    await expect(input).toBeFocused();
    await browser.keyboard.press("Escape");
    await expect(input).toBeHidden();
    await expect(opener).toBeFocused();
    await browser.keyboard.press(shortcut);
    await input.fill(term + "zzzzzz");
    await expect(
      screen.getByText(shortcut.endsWith("j") ? "No matching sessions." : "No matches."),
    ).toBeVisible();
    await browser.keyboard.press("Enter");
    await expect(input).toBeFocused();

    if (shortcut === "Meta+j") {
      await input.fill("lon");

      const selectedVisible = () =>
        browser.evaluate(() => {
          const row = document.querySelector('a[data-session-key][data-selected="true"]');
          const bounds = row?.getBoundingClientRect();

          return !!bounds && row?.contains(document.elementFromPoint(bounds.x + 10, bounds.y + 10));
        });

      await browser.keyboard.press("Control+p");
      await expect.poll(selectedVisible).toBe(true);
      await input.fill("long");
      await expect.poll(selectedVisible).toBe(true);
    }

    await input.fill(term);
    const rows = browser.locator('[data-testid="session-switcher"] a[href*="/s/"], [cmdk-item]');
    await expect(rows).toHaveCount(2);
    const target = (await rows.first().textContent())?.includes(term + "A") ? first : second;
    await browser.keyboard.press("ArrowUp");
    await expect(rows.nth(1)).toHaveAttribute("data-selected", "true");
    await browser.keyboard.press("ArrowDown");
    await expect(rows.first()).toHaveAttribute("data-selected", "true");
    await browser.keyboard.press("ArrowDown");
    await expect(rows.nth(1)).toHaveAttribute("data-selected", "true");
    await browser.keyboard.press("ArrowUp");
    await expect(rows.first()).toHaveAttribute("data-selected", "true");
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL(`/b/${bot.id}/s/${target}`);
    await expect(input).toBeHidden();
  });
}
