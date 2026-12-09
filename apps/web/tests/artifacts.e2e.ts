import { mkdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { expect, test } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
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
    await screen.getByRole("link", new RegExp(`^${fileName}`)).click();

    await expect(browser).toHaveURL(new RegExp(`/b/default/artifacts\\?.*artifact=${artifactId}`));
    await expect(screen.getByText("Initial draft.")).toBeVisible();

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
          .find((a) => a.textContent?.trim() === "Download")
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

    // Mobile viewport drills down from list to detail and back.
    await browser.setViewport({ width: 390, height: 844 });
    await screen.getByRole("button", "All artifacts", { exact: true }).click();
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
