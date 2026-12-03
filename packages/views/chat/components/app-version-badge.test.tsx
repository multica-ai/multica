import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { AppVersionBadge } from "./app-version-badge";

describe("AppVersionBadge", () => {
  it("renders the build tag for users to compare with a release", () => {
    render(<AppVersionBadge version="v0.13.0-phase1.8" />);
    expect(screen.getByText("v0.13.0-phase1.8")).toHaveAttribute(
      "data-app-version",
      "v0.13.0-phase1.8",
    );
  });

  it("stays hidden when a build did not inject a version", () => {
    const { container } = render(<AppVersionBadge version="  " />);
    expect(container).toBeEmptyDOMElement();
  });
});
