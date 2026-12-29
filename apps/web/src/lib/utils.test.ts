import { expect, test } from "vite-plus/test";
import { cn } from "./utils";

test("cn merges custom dex radius tokens with stock Tailwind rounded utilities", () => {
  expect(cn("rounded-dex-field", "rounded-full")).toBe("rounded-full");
  expect(cn("rounded-dex-group", "rounded-none")).toBe("rounded-none");
  expect(cn("rounded-xl", "rounded-dex-group")).toBe("rounded-dex-group");
  expect(cn("rounded-dex-field", "rounded-dex-row")).toBe("rounded-dex-row");
  expect(cn("rounded-dex-field", "@lg/composer:rounded-full")).toBe(
    "rounded-dex-field @lg/composer:rounded-full",
  );
});
