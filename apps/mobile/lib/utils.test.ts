import { describe, expect, it } from "vitest";

import { cn } from "./utils";

describe("cn", () => {
  it("keeps the text color when merged with a role-named font size", () => {
    expect(cn("text-foreground", "text-body-sm")).toBe("text-foreground text-body-sm");
  });

  it("lets a later text color replace the earlier one", () => {
    expect(cn("text-foreground text-base", "text-body-sm font-medium", "text-primary-foreground")).toBe(
      "text-body-sm font-medium text-primary-foreground"
    );
  });

  it("lets a later font size replace the earlier one and keeps the color", () => {
    expect(cn("text-sm", "text-body-sm", "text-muted-foreground")).toBe(
      "text-body-sm text-muted-foreground"
    );
  });
});
