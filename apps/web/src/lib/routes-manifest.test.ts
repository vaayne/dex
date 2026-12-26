import { expect, test } from "vite-plus/test";
import { isNativeHostPath, isSurfacePath, resolveRoute, routeManifest } from "./routes-manifest";

test("routes.json keeps /board on the Web Surface and native shell routes on native", () => {
  expect(routeManifest.defaultPath).toBe("/b/default");

  expect(isSurfacePath("/board")).toBe(true);
  expect(isSurfacePath("/board?bot=alpha")).toBe(true);
  expect(isSurfacePath("/board?bot=alpha&task=T-12")).toBe(true);
  expect(isSurfacePath("/board/T-12")).toBe(true);
  expect(isSurfacePath("/b/default")).toBe(true);
  expect(isSurfacePath("/b/default/s/42")).toBe(true);
  expect(isSurfacePath("/artifacts")).toBe(true);
  expect(isSurfacePath("/sessions")).toBe(true);
  expect(isSurfacePath("/automations")).toBe(true);
  expect(isSurfacePath("/integrations")).toBe(true);
  expect(isSurfacePath("/settings/runners?desktop=r1")).toBe(true);
  expect(isNativeHostPath("/settings/runners?desktop=r1")).toBe(false);

  expect(isNativeHostPath("/bots")).toBe(true);
  expect(isNativeHostPath("/settings")).toBe(true);
  expect(isNativeHostPath("/settings/general")).toBe(true);
  expect(isNativeHostPath("/settings/providers")).toBe(true);
  expect(isNativeHostPath("/settings/runners")).toBe(true);
  expect(isNativeHostPath("/settings/prompts")).toBe(true);
  expect(isNativeHostPath("/settings/about")).toBe(true);
  expect(isSurfacePath("/settings/providers")).toBe(false);
  expect(isSurfacePath("/settings/runners")).toBe(false);
  expect(isSurfacePath("/settings/prompts")).toBe(false);
  expect(isSurfacePath("/settings/about")).toBe(false);
  expect(isNativeHostPath("/board")).toBe(false);
});

test("routes.json redirects legacy aliases and rejects unsafe or invalid paths", () => {
  expect(resolveRoute("/")).toEqual({
    path: "/b/default",
    spec: expect.objectContaining({ id: "bot-main", owner: "surface" }),
    params: { botId: "default" },
  });

  expect(resolveRoute("/tasks/T-12")).toEqual({
    path: "/board/T-12",
    spec: expect.objectContaining({ id: "task-detail", owner: "surface" }),
    params: { taskKey: "T-12" },
  });

  expect(resolveRoute("/b/alpha/skills")?.path).toBe("/b/alpha/integrations?section=skills");
  expect(resolveRoute("/b/alpha/channels")?.path).toBe("/b/alpha/bot#channels");
  expect(resolveRoute("/b/alpha/artifacts?artifact=abc&version=2")?.path).toBe(
    "/artifacts?artifact=abc&version=2",
  );
  expect(resolveRoute("/settings/secrets")?.path).toBe("/integrations?section=secrets");

  expect(resolveRoute("//evil.example/board")).toBeNull();
  expect(resolveRoute("/b/default/s/0")).toBeNull();
  expect(resolveRoute("/b/default/s/not-a-number")).toBeNull();
});
