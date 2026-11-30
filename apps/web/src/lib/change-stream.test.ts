import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { expect, test } from "vite-plus/test";
import { getBoardAttentionOptions } from "../api/generated/@tanstack/react-query.gen";
import { invalidateTasks } from "./change-stream";

test("refreshes filtered Task lists, Task detail, and Board attention together", async () => {
  const client = new QueryClient();
  const list = [{ _id: "listTasks", query: { botId: "default", blocked: true } }];
  const detail = [{ _id: "getTask", path: { taskKey: "T-42" } }];
  const executions = [{ _id: "listTaskExecutions", path: { taskKey: "T-42" } }];
  const attention = getBoardAttentionOptions().queryKey;
  const held = [{ _id: "listHeldEvents" }];

  for (const key of [list, detail, executions, attention, held]) client.setQueryData(key, {});

  await invalidateTasks(client);

  expect(client.getQueryState(list)?.isInvalidated).toBe(true);
  expect(client.getQueryState(detail)?.isInvalidated).toBe(true);
  expect(client.getQueryState(executions)?.isInvalidated).toBe(true);
  expect(client.getQueryState(attention)?.isInvalidated).toBe(true);
  expect(client.getQueryState(held)?.isInvalidated).toBe(true);
});

test("restarts an initial Board fetch that began before the change", async () => {
  const client = new QueryClient();
  const queryKey = getBoardAttentionOptions().queryKey;
  const before = Promise.withResolvers<string>();
  let requests = 0;

  const observer = new QueryObserver(client, {
    queryKey,
    queryFn: () => (++requests === 1 ? before.promise : Promise.resolve("current")),
  });

  const unsubscribe = observer.subscribe(() => {});

  try {
    const refresh = invalidateTasks(client);

    before.resolve("outdated");
    await refresh;
    expect(observer.getCurrentResult().data).toBe("current");
  } finally {
    unsubscribe();
  }
});
