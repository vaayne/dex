import { expect } from "e2e";
import type { Client } from "../../src/api/generated/client";
import type { Artifact } from "../../src/api/generated/types.gen";
import { getSession, listArtifacts, sendMessage } from "../../src/api/generated/sdk.gen";

type ArtifactSession = { botId: string; sessionId: number };

export async function waitForArtifactTurn(client: Client, path: ArtifactSession) {
  await expect
    .poll(async () => (await getSession({ client, path, throwOnError: true })).data.busy)
    .toBe(false);
}

/** Publish a file already written in the fixture Session's real workspace. */
export async function publishArtifact(
  client: Client,
  path: ArtifactSession,
  file: string,
  { id, version = 1 }: { id?: string; version?: number } = {},
) {
  await sendMessage({
    client,
    path,
    body: {
      id: crypto.randomUUID(),
      text: `artifact_publish ${JSON.stringify({ path: file, artifactId: id })}`,
    },
    throwOnError: true,
  });
  let item: Artifact | undefined;

  await expect
    .poll(async () => {
      const { data } = await listArtifacts({ client, query: {}, throwOnError: true });
      item = data.artifacts.find((entry) => (id ? entry.id === id : entry.name === file));

      return item?.version;
    })
    .toBe(version);

  // A visible Version does not mean the turn has settled. Keep the next test's status isolated.
  await waitForArtifactTurn(client, path);

  if (!item) throw new Error(`Published artifact missing: ${file}`);

  return item;
}
