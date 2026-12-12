import { mkdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { expect, test } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  deleteArtifact,
  listArtifacts,
  patchSessionSettings,
  sendMessage,
} from "../src/api/generated/sdk.gen";

test("shows session artifacts in a popover and previews versions on the Artifacts page", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspaceDir = join(dataDir, "agents", "default", "workspace");
  const fileName = `report-${Date.now()}.md`;
  const renamedFile = `renamed-${fileName}`;

  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: session } = await createBotSession({
    client,
    path: { botId: "default" },
    throwOnError: true,
  });

  const path = { botId: "default", sessionId: session.id };
  await app.open(`/b/default/s/${session.id}`);

  await mkdir(workspaceDir, { recursive: true });
  await writeFile(join(workspaceDir, fileName), "# Report v1\n\nInitial draft.\n");

  let artifactId = "";

  try {
    await patchSessionSettings({
      client,
      path,
      body: { provider: "faux", modelId: "tool" },
      throwOnError: true,
    });
    await sendMessage({
      client,
      path,
      body: { id: crypto.randomUUID(), text: `artifact_publish ${JSON.stringify({ path: fileName })}` },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: { botId: "default" }, throwOnError: true });
        artifactId = data.artifacts.find((item) => item.name === fileName)?.id ?? "";

        return artifactId !== "";
      })
      .toBe(true);

    // Clicking Artifacts opens the session popover listing this session's published artifact.
    await screen.getByRole("button", "Artifacts", { exact: true }).click();
    await expect(screen.getByText("Session artifacts")).toBeVisible();
    await expect(screen.getByRole("link", "All artifacts", { exact: true })).toBeVisible();
    await browser
      .locator('[data-slot="popover-content"]')
      .getByRole("link", new RegExp(`^${fileName}`))
      .click();

    await expect(browser).toHaveURL(new RegExp(`/artifacts\\?.*artifact=${artifactId}`));
    await expect(screen.getByText("Initial draft.")).toBeVisible();

    // A legacy bookmark reaches the same selected artifact and preserves its session hint.
    await app.open(`/b/default/artifacts?artifact=${artifactId}&session=${session.id}`);
    await expect(browser).toHaveURL(new RegExp(`/artifacts\\?.*session=${session.id}`));
    await expect(screen.getByText("Initial draft.")).toBeVisible();
    await screen.getByRole("searchbox", "Search artifacts").fill("nomatchingartifact");
    await expect(screen.getByText("No matching artifacts")).toBeVisible();
    await screen.getByRole("button", "Reset").click();

    // Publishing version 2 updates the preview and exposes the version selector.
    await writeFile(join(workspaceDir, fileName), "# Report v2\n\nUpdated summary.\n");
    await sendMessage({
      client,
      path,
      body: {
        id: crypto.randomUUID(),
        text: `artifact_publish ${JSON.stringify({ path: fileName, artifactId })}`,
      },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: { botId: "default" }, throwOnError: true });

        return data.artifacts.find((item) => item.id === artifactId)?.version;
      })
      .toBe(2);

    const downloadHref = () =>
      browser.evaluate(() =>
        [...document.querySelectorAll("a")]
          .find(
            (a) =>
              a.getAttribute("aria-label") === "Download" &&
              !a.closest("[inert]") &&
              a.closest('[aria-label="Artifact detail"]'),
          )
          ?.getAttribute("href"),
      );

    await expect.poll(downloadHref).toBe(`/api/artifacts/${artifactId}/versions/2`);
    await expect(screen.getByText("Updated summary.")).toBeVisible();

    // Switching back to v1 updates both Download href and preview content.
    await screen.getByRole("button", "Version 2 of 2", { exact: true }).click();
    await screen.getByRole("button", "Version 1", { exact: true }).click();
    await expect.poll(downloadHref).toBe(`/api/artifacts/${artifactId}/versions/1`);
    await expect(screen.getByText("Initial draft.")).toBeVisible();

    // Renaming updates the title without losing the selected version.
    await screen.getByRole("button", "More actions", { exact: true }).click();
    await screen.getByRole("menuitem", "Rename").click();
    const rename = screen.getByRole("dialog", "Rename artifact");
    await rename.getByRole("textbox", "Name").fill(renamedFile);
    await rename.getByRole("button", "Save").click();
    await expect(rename).toBeHidden();
    await expect(screen.getByRole("heading", renamedFile)).toBeVisible();

    // A second Bot contributes a new Version. The older Session hint selects
    // the latest Version from that Session, not the latest global Version.
    const { data: other } = await createBot({
      client,
      body: { name: "Artifacts Lab", provider: "faux", modelId: "tool" },
      throwOnError: true,
    });

    const { data: otherSession } = await createBotSession({
      client,
      path: { botId: other.id },
      throwOnError: true,
    });

    const otherDir = join(dataDir, "agents", other.id, "workspace");

    await mkdir(otherDir, { recursive: true });
    await writeFile(join(otherDir, fileName), "# Report v3\n\nCross-bot draft.\n");

    try {
      await sendMessage({
        client,
        path: { botId: other.id, sessionId: otherSession.id },
        body: {
          id: crypto.randomUUID(),
          text: `artifact_publish ${JSON.stringify({ path: fileName, artifactId })}`,
        },
        throwOnError: true,
      });
      await expect
        .poll(async () => {
          const { data } = await listArtifacts({ client, query: {}, throwOnError: true });

          return data.artifacts.find((item) => item.id === artifactId)?.version;
        })
        .toBe(3);
      await app.open(`/artifacts?artifact=${artifactId}&session=${session.id}`);
      await expect(screen.getByText("Updated summary.")).toBeVisible();
      await screen.getByRole("button", "More actions", { exact: true }).click();
      await screen.getByRole("menuitem", "Continue editing").click();
      await expect(browser).toHaveURL(`/b/default/s/${session.id}`);
      await expect(browser.locator("textarea").first()).toHaveValue(new RegExp(`version 2\\)`));
      await screen
        .getByRole("navigation", "Workspace")
        .getByRole("link", "Artifacts", { exact: true })
        .click();
      await expect(browser).toHaveURL("/artifacts");
      await expect(screen.getByText("Cross-bot draft.")).toBeVisible();
      await screen.getByRole("button", "HTML", { exact: true }).click();
      await expect(screen.getByText("No matching artifacts")).toBeVisible();
      await screen.getByRole("button", "Reset").click();
      await screen.getByRole("button", /Artifacts Lab 1/).click();
      await expect(screen.getByText("Cross-bot draft.")).toBeVisible();
      await screen.getByRole("button", "Hide artifact list").click();
      await expect(screen.getByRole("searchbox", "Search artifacts")).toBeHidden();
      await screen.getByRole("button", "Show artifact list").click();
      await expect(screen.getByRole("searchbox", "Search artifacts")).toBeVisible();
    } finally {
      await rm(join(otherDir, fileName), { force: true });
    }

    await app.open(`/artifacts?artifact=${artifactId}`);

    // Mobile viewport drills down from list to detail and back.
    await browser.setViewport({ width: 390, height: 844 });
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const trigger = document.querySelector('[aria-label^="Version "]');
          const bounds = trigger?.getBoundingClientRect();

          return !!bounds && bounds.width >= 44 && bounds.height >= 44;
        }),
      )
      .toBe(true);
    await screen.getByRole("button", "All artifacts", { exact: true }).click();

    const chipSizes = await browser.evaluate(() =>
      [...document.querySelectorAll('[aria-label="Filter by type"] button')].map((button) => {
        const bounds = button.getBoundingClientRect();

        return Math.min(bounds.width, bounds.height);
      }),
    );

    expect(chipSizes).toHaveLength(6);
    expect(chipSizes.every((size) => size >= 44)).toBe(true);
    await expect(screen.getByRole("button", new RegExp(renamedFile))).toBeVisible();
    await screen.getByRole("button", new RegExp(renamedFile)).click();
    await expect(screen.getByRole("heading", renamedFile)).toBeVisible();

    // Deleting removes the artifact and shows the empty state.
    await screen.getByRole("button", "More actions", { exact: true }).click();
    await screen.getByRole("menuitem", "Delete").click();
    const confirm = screen.getByRole("dialog", "Delete artifact?");
    await confirm.getByRole("button", "Delete artifact").click();
    await expect(confirm).toBeHidden();
    await expect(screen.getByText("No artifacts yet")).toBeVisible();
    artifactId = "";
  } finally {
    await rm(join(workspaceDir, fileName), { force: true });

    if (artifactId) await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
  }
});
