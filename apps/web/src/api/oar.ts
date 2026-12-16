import { listOarRuntimes as list, setupOar as setup } from "./generated/sdk.gen";
import type { OarEvent, SetupOarData } from "./generated/types.gen";

export type { OarEvent, OarRuntime } from "./generated/types.gen";

export async function listOarRuntimes(runnerId: string, signal: AbortSignal) {
  const { data } = await list({ body: { runnerId }, signal, throwOnError: true });

  return data.runtimes;
}

export async function setupOar(
  body: SetupOarData["body"],
  onEvent: (event: OarEvent) => void,
  signal: AbortSignal,
) {
  const { response } = await setup({ body, signal, parseAs: "stream", throwOnError: true });
  const reader = response.body?.pipeThrough(new TextDecoderStream()).getReader();
  const interrupted = "The Runner disconnected before OAR finished.";

  if (!reader) throw new Error(interrupted);

  let pending = "";

  try {
    for (;;) {
      // eslint-disable-next-line no-await-in-loop
      const { done, value } = await reader.read();

      if (done) throw new Error(interrupted);

      const lines = (pending + value).split("\n");
      pending = lines.pop()!;

      for (const line of lines) {
        if (!line.trim()) continue;

        const event: OarEvent = JSON.parse(line);

        if (event.kind === "error") throw new Error(event.message || "OAR setup failed.");

        if (event.kind === "done") return;

        onEvent(event);

        if (event.kind === "manual") return;
      }
    }
  } finally {
    await reader.cancel();
  }
}
