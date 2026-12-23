import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Locator, type Page } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { createBot, createTask, getTask, updateTask } from "../src/api/generated/sdk.gen";

test("adds and reads Task Timeline attachments across an assignee change", async ({ app, browser }) => {
  // Given a Task assigned to a Bot outside the current Board context.
  await app.open("/board");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: assignee } = await createBot({
    client,
    body: { name: "Design Bot", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: "Verify the launch layout", assigneeBotId: assignee.id },
    throwOnError: true,
  });

  const chromiumBrowser = await chromium.launch();

  try {
    const page = await chromiumBrowser.newPage({ viewport: { width: 1280, height: 900 } });
    page.setDefaultTimeout(5000);
    const taskUrl = origin + "/board/" + task.key;
    await page.goto(taskUrl);

    const timeline = page.getByRole("region", { name: "Timeline" });
    const note = timeline.getByRole("textbox", { name: "Task note" });
    const attach = timeline.getByRole("button", { name: "Attach files" });
    const send = timeline.getByRole("button", { name: "Send", exact: true });

    const picker = timeline.locator("input[type=file]");
    await note.fill("A note with an oversized file");

    // An 18 MiB file exceeds the Timeline limit even when Chat can upload it.
    const rejectedName = "oversized.png";
    let uploadRequests = 0;

    page.on("request", (request) => {
      if (
        request.method() === "POST" &&
        new URL(request.url()).pathname === `/api/bots/${assignee.id}/uploads`
      )
        uploadRequests++;
    });

    async function checkRejectedFile() {
      const error = timeline.getByRole("alert").filter({ hasText: "Larger than 16 MiB" });
      await error.waitFor();
      expect(await send.isDisabled()).toBe(true);
      await timeline.getByRole("button", { name: `Remove ${rejectedName}` }).click();
      expect(await send.isEnabled()).toBe(true);
      expect(uploadRequests).toBe(0);
    }

    async function addOversizedFile(eventType: "paste" | "drop") {
      await note.evaluate(
        (element, { type, name }) => {
          const data = new DataTransfer();
          data.items.add(new File([new Uint8Array(18 * 2 ** 20)], name, { type: "image/png" }));
          const options = { bubbles: true, cancelable: true };
          element.dispatchEvent(
            type === "paste"
              ? new ClipboardEvent(type, { ...options, clipboardData: data })
              : new DragEvent(type, { ...options, dataTransfer: data }),
          );
        },
        { type: eventType, name: rejectedName },
      );
    }

    await picker.setInputFiles({
      name: rejectedName,
      mimeType: "image/png",
      buffer: Buffer.alloc(18 * 2 ** 20),
    });
    await checkRejectedFile();
    await addOversizedFile("paste");
    await checkRejectedFile();
    await addOversizedFile("drop");
    await checkRejectedFile();
    await note.fill("");

    const file = {
      name: "launch-review-checklist-and-release-notes.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("Check layout and attach the preview."),
    };

    // The test uses a real PNG and a real file upload for clipboard, drop and picker input.
    await attach.waitFor();

    const png = await page.evaluate(() => {
      const canvas = document.createElement("canvas");
      canvas.width = 480;
      canvas.height = 256;
      const context = canvas.getContext("2d");

      if (!context) throw new Error("Missing canvas context");
      context.fillStyle = "#e9cfae";
      context.fillRect(0, 0, 480, 256);
      context.fillStyle = "#365956";
      context.fillRect(26, 24, 428, 208);
      context.fillStyle = "#f4e3ba";
      context.font = "36px Georgia";
      context.fillText("Launch layout", 54, 100);
      context.fillRect(54, 134, 108, 56);
      context.fillRect(182, 134, 108, 56);
      context.fillRect(310, 134, 108, 56);

      return canvas.toDataURL("image/png");
    });

    const upload = Promise.withResolvers<void>();
    await page.route(
      `**/api/bots/${assignee.id}/uploads`,
      async (route) => {
        await upload.promise;
        await route.continue();
      },
      { times: 1 },
    );

    try {
      await note.evaluate((element, source) => {
        const data = new DataTransfer();
        const bytes = Uint8Array.from(atob(source.split(",")[1]), (value) => value.charCodeAt(0));
        data.items.add(new File([bytes], "launch-preview.png", { type: "image/png" }));
        element.dispatchEvent(
          new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: data }),
        );
      }, png);
      await timeline.getByText("Uploading…", { exact: true }).waitFor();
      expect(await send.isDisabled()).toBe(true);
    } finally {
      upload.resolve();
    }

    await note.evaluate((element) => {
      const dataTransfer = new DataTransfer();
      dataTransfer.items.add(new File(["Remove this file"], "discard.txt", { type: "text/plain" }));
      element.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer }));
    });
    const remove = timeline.getByRole("button", { name: "Remove discard.txt" });
    await remove.click();
    expect(await remove.count()).toBe(0);
    const chooser = page.waitForEvent("filechooser");
    await attach.click();
    await (await chooser).setFiles(file);

    // When the Owner sends a note with both attachments, the entry has a working preview and download.
    await note.fill("Please check the spacing and use the attached checklist.");
    await send.click();
    const image = timeline.getByRole("button", { name: "Preview image: launch-preview.png" });
    await image.click();
    await page
      .getByRole("dialog", { name: "launch-preview.png" })
      .getByRole("button", { name: "Close" })
      .click();
    const downloadLink = timeline.getByRole("link", { name: new RegExp(file.name) });
    await downloadLink.waitFor();
    const href = await downloadLink.getAttribute("href");
    expect(href).toMatch(new RegExp(`^/api/bots/${assignee.id}/uploads/`));
    const download = page.waitForEvent("download");
    await downloadLink.click();
    expect((await download).suggestedFilename()).toBe(file.name);
    await expect
      .poll(() => image.getByRole("img").evaluate((element: HTMLImageElement) => element.naturalWidth))
      .toBe(480);

    const screenshotDir = process.env.DEX_TIMELINE_SCREENSHOTS;

    const draftImage = {
      name: "next-preview.png",
      mimeType: "image/png",
      buffer: Buffer.from(png.split(",")[1], "base64"),
    };

    if (screenshotDir) {
      await mkdir(screenshotDir, { recursive: true });
      await picker.setInputFiles([draftImage, { ...file, name: "QA notes.txt" }]);
      await note.fill("One more pass on mobile.");
      await expect.poll(() => send.isEnabled()).toBe(true);
      await captureTimeline(page, timeline, screenshotDir);

      await timeline.getByRole("button", { name: "Remove QA notes.txt" }).click();
    } else {
      await picker.setInputFiles(draftImage);
    }

    // Then the Owner can send with an empty note and still fetch historical files after reassignment.
    await note.fill("");
    await send.click();
    await timeline.getByRole("button", { name: "Preview image: next-preview.png" }).waitFor();

    const path = { taskKey: task.key };
    const { data: latest } = await getTask({ client, path, throwOnError: true });

    const { data: reassigned } = await updateTask({
      client,
      path,
      headers: { "If-Match": latest.task.revision },
      body: { assigneeBotId: "default" },
      throwOnError: true,
    });

    expect(reassigned.assigneeBotId).toBe("default");
    await page.reload();
    await downloadLink.waitFor();
    expect(await downloadLink.getAttribute("href")).toBe(href);
    const persistedDownload = page.waitForEvent("download");
    await downloadLink.click();
    expect((await persistedDownload).suggestedFilename()).toBe(file.name);
  } finally {
    await chromiumBrowser.close();
  }
});

async function captureTimeline(page: Page, timeline: Locator, directory: string) {
  // The viewport and color scheme are shared by all captures on this page.
  /* eslint-disable eslint/no-await-in-loop */
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: width === 1280 ? 900 : 844 });

    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme });
      await page.waitForFunction(
        (dark) => document.documentElement.classList.contains("dark") === dark,
        colorScheme === "dark",
      );
      await timeline.evaluate((element) => element.scrollIntoView({ block: "start" }));
      await page.screenshot({
        path: join(directory, `timeline-${width}-${colorScheme}.png`),
        animations: "disabled",
      });
    }
  }
  /* eslint-enable eslint/no-await-in-loop */
}
