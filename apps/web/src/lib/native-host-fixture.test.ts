import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import ts from "typescript";
import { expect, test } from "vite-plus/test";
import { decodeNativeAppInfo, decodeNativeShare } from "./native-host";
import fixture from "../../../../docs/fixtures/host-bridge.json";

test("the Web bridge accepts every sample and lists every operation and enum value", () => {
  // JSON imports widen literals to string. Check the original literals in the
  // same module as HostMessage so the private wire types stay private.
  const path = fileURLToPath(new URL("./native-host.ts", import.meta.url));

  const options = {
    strict: true,
    skipLibCheck: true,
    target: ts.ScriptTarget.ESNext,
    module: ts.ModuleKind.Preserve,
  };

  const host = ts.createCompilerHost(options);
  const read = host.readFile;
  const samples = [...fixture.webToHost, ...fixture.platform, ...fixture.legacy];
  host.readFile = (name) =>
    name !== path
      ? read(name)
      : `${read(name)}
    const samples = ${JSON.stringify(samples)} as const satisfies readonly HostMessage[];
    const enums = ${JSON.stringify(fixture.enums)} as const;
    type Check<T extends true> = T;
    type Covers<A,B> = [A,B] extends [B,A] ? true : false;
    type Ops = Check<Covers<typeof samples[number]["op"],HostMessage["op"]>>;
    type Values = Check<Covers<{[K in keyof typeof enums]: typeof enums[K][number]},{
      readonly appearance: Extract<HostMessage,{op:"appearance"}>["value"];
      readonly chatWidth: Extract<HostMessage,{op:"chatWidth"}>["value"];
      readonly haptic: Haptic;
      readonly notify: Extract<HostMessage,{op:"notify"}>["kind"];
      readonly command: NativeCommand;
      readonly mobileTab: MobileTab;
      readonly managed: NativeAppUpdateManaged;
      readonly phase: NativeAppUpdatePhase;
      readonly oauth: NativeMcpOAuthResult["status"];
      readonly quotaKind: QuotaSummary["kind"];
    }>>;
  `;
  const program = ts.createProgram([path], options, host);
  const errors = program.getSemanticDiagnostics(program.getSourceFile(path));
  expect(errors.map((error) => ts.flattenDiagnosticMessageText(error.messageText, "\n"))).toEqual([]);
});

test("host events have Web listeners and valid share and update details", () => {
  const events = fixture.hostToWeb;
  const names = new Set<string>();

  for (const file of [
    "native-host.ts",
    "chat-width.ts",
    "../components/theme.tsx",
    "../components/bot-layout.tsx",
    "../components/provider-quota.tsx",
  ]) {
    const source = readFileSync(new URL(file, import.meta.url), "utf8");

    for (const match of source.matchAll(/addEventListener\("(dex-native-[a-z-]+)"/g)) names.add(match[1]);
  }

  expect(names).toEqual(new Set(Object.keys(events)));
  expect(decodeNativeShare(events["dex-native-share"])).toEqual(events["dex-native-share"]);
  expect(decodeNativeAppInfo(events["dex-native-app-info"])).toEqual(events["dex-native-app-info"]);
});
