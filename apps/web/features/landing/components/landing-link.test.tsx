import type { ComponentProps } from "react";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import Link from "./landing-link";

vi.mock("../i18n/context", () => ({ useOptionalLocale: () => "zh-Hans" }));
vi.mock("next/link", () => ({
  default: (props: ComponentProps<"a">) => <a data-next-link="" {...props} />,
}));

describe("landing links", () => {
  it.each(["/docs", "/docs/zh/cli#install", "/docs?q=cli", "/docs#start"])(
    "leaves %s to the docs app without Next.js prefetching",
    (href) => {
      render(<Link href={href}>Docs</Link>);
      const link = screen.getByRole("link", { name: "Docs" });
      expect(link).toHaveAttribute("href", href);
      expect(link).not.toHaveAttribute("data-next-link");
    },
  );

  it.each([
    ["/download", "/zh/download"],
    ["/docs-tools", "/docs-tools"],
  ])("keeps %s in the web router", (href, expected) => {
    render(<Link href={href}>Web</Link>);
    const link = screen.getByRole("link", { name: "Web" });
    expect(link).toHaveAttribute("data-next-link");
    expect(link).toHaveAttribute("href", expected);
  });
});
