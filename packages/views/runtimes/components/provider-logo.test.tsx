import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import arealLogo from "./areal-logo.png";
import museappLogo from "./museapp-logo.svg";
import { ProviderLogo } from "./provider-logo";

describe("ProviderLogo", () => {
  it.each([
    ["museapp", museappLogo],
    ["areal", arealLogo],
  ] as const)("draws the %s mark", (provider, logo) => {
    const { container } = render(<ProviderLogo provider={provider} className="h-4 w-4" />);
    const img = container.querySelector("img");
    expect(img).not.toBeNull();
    // Vite returns a URL and Next hands back a static image object.
    expect(img?.getAttribute("src")).toBe(typeof logo === "string" ? logo : logo.src);
  });

  it("still falls back for a provider it has no mark for", () => {
    const { container } = render(<ProviderLogo provider="no-such-provider" />);
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("svg")).not.toBeNull();
  });
});
