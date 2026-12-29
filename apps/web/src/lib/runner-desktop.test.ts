import { describe, expect, it } from "vitest";
import {
  desktopAddressKey,
  desktopAddressLabel,
  desktopAddressSummary,
  isValidDesktopAddress,
  selectDesktopAddress,
  type DesktopAddressChoice,
} from "./runner-desktop";

const tailnet: DesktopAddressChoice = {
  kind: "tailscale",
  url: "https://runner.example.ts.net:7443/",
};

const direct: DesktopAddressChoice = {
  kind: "direct",
  url: "http://192.168.1.42:7444/t/A3K9M7",
};

const directLegacy: DesktopAddressChoice = {
  kind: "direct",
  url: "http://192.168.1.43:7444/?token=0123456789abcdef0123456789abcdef",
};

describe("desktop address validation", () => {
  it("accepts the official Tailnet HTTPS root and both Direct token forms", () => {
    expect(isValidDesktopAddress(tailnet)).toBe(true);
    expect(isValidDesktopAddress(direct)).toBe(true);
    expect(isValidDesktopAddress(directLegacy)).toBe(true);
  });

  it("rejects credentials, extra queries, non-IP Direct hosts, and loopback Direct", () => {
    expect(
      isValidDesktopAddress({ kind: "tailscale", url: "https://user@runner.example.ts.net:7443/" }),
    ).toBe(false);
    expect(isValidDesktopAddress({ kind: "tailscale", url: "https://runner.example.ts.net:7443/?x=1" })).toBe(
      false,
    );
    expect(isValidDesktopAddress({ kind: "direct", url: "https://192.168.1.42:7444/t/A3K9M7" })).toBe(false);
    expect(isValidDesktopAddress({ kind: "direct", url: "http://runner.example.ts.net:7444/t/A3K9M7" })).toBe(
      false,
    );
    expect(isValidDesktopAddress({ kind: "direct", url: "http://127.0.0.1:7444/t/A3K9M7" })).toBe(false);
    expect(isValidDesktopAddress({ kind: "direct", url: "http://192.168.1.42:7444/" })).toBe(false);
    expect(isValidDesktopAddress({ kind: "direct", url: "http://192.168.1.42:7444/?token=x&admin=1" })).toBe(
      false,
    );
    expect(isValidDesktopAddress({ kind: "direct", url: "http://192.168.1.42:7444/t/A3K9M7#f" })).toBe(false);
  });
});

describe("desktop address selection", () => {
  it("defaults to the Tailnet address when both routes exist", () => {
    expect(selectDesktopAddress([direct, tailnet], undefined)).toEqual(tailnet);
  });

  it("remembers the chosen Direct network instead of the token", () => {
    const saved = desktopAddressKey(direct);
    expect(saved).toBe("direct|192.168.1.42:7444");
    expect(saved).not.toContain("A3K9M7");
    expect(selectDesktopAddress([tailnet, direct], saved)).toEqual(direct);
  });

  it("falls back to a usable address when the remembered network is gone", () => {
    expect(selectDesktopAddress([directLegacy], desktopAddressKey(direct))).toEqual(directLegacy);
    expect(selectDesktopAddress([], desktopAddressKey(direct))).toBeUndefined();
  });

  it("labels each route with its network requirement and no token text", () => {
    expect(desktopAddressLabel(tailnet)).toContain("Tailnet");
    expect(desktopAddressLabel(tailnet)).toContain("same tailnet");
    expect(desktopAddressLabel(direct)).toContain("Direct");
    expect(desktopAddressLabel(direct)).toContain("192.168.1.42");
    expect(desktopAddressLabel(direct)).not.toContain("A3K9M7");
    expect(desktopAddressLabel(directLegacy)).not.toContain("0123456789abcdef");
    expect(desktopAddressSummary(tailnet)).toBe("Tailnet · runner.example.ts.net:7443");
    expect(desktopAddressSummary(direct)).toBe("Direct · 192.168.1.42:7444");
    expect(desktopAddressSummary(direct)).not.toContain("A3K9M7");
  });
});
