import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { getProviderQuotaOptions } from "../api/generated/@tanstack/react-query.gen";
import type { ProviderQuota as Quota } from "../api/generated/types.gen";
import { ProviderQuota } from "./provider-quota";

function renderQuota(quota: Quota) {
  const client = new QueryClient();
  client.setQueryData(getProviderQuotaOptions({ path: { providerId: "demo" } }).queryKey, quota);

  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <ProviderQuota providerId="demo" name="Demo" />
    </QueryClientProvider>,
  );
}

test("account limits and window usage are independent", () => {
  const limited = renderQuota({
    supported: true,
    plan: "Pro",
    rateLimited: true,
    windows: [{ label: "Daily", usedPercent: 25, resetsAt: "2099-01-01T00:00:00Z" }],
  });

  expect(limited).toContain("Rate limited");
  expect(limited).toContain('aria-label="Pro Daily"');
  expect(limited).toContain("25% used");
  expect(limited).toContain("Resets in");

  const full = renderQuota({
    supported: true,
    rateLimited: false,
    windows: [{ durationMs: 18000000, usedPercent: 100 }],
  });

  expect(full).not.toContain("Rate limited");
  expect(full).toContain("5 h");
  expect(full).toContain("100% used");
});

test("an empty account differs from an unsupported runtime", () => {
  expect(renderQuota({ supported: true, rateLimited: false, windows: [] })).toContain("no usage windows");
  expect(renderQuota({ supported: false, rateLimited: false, windows: [] })).toContain(
    "does not report quota",
  );
});
