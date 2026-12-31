import { cleanup, fireEvent, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { BreadcrumbHeader } from "./breadcrumb-header";

vi.mock("./page-header", () => ({
  PageHeader: ({ children }: { children: React.ReactNode }) => <header>{children}</header>,
}));

vi.mock("../navigation", () => ({
  AppLink: ({
    href,
    children,
    newTabTitle: _newTabTitle,
    ...rest
  }: {
    href: string;
    children?: React.ReactNode;
    newTabTitle?: string;
  } & React.AnchorHTMLAttributes<HTMLAnchorElement>) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));

afterEach(cleanup);

describe("BreadcrumbHeader", () => {
  it("renders up to 3 ancestor segments inline without an overflow button", () => {
    renderWithI18n(
      <BreadcrumbHeader
        segments={[
          { href: "/docs", label: "Docs" },
          { href: "/docs/eng", label: "Engineering" },
          { href: "/docs/eng/rfc", label: "RFCs" },
        ]}
        leaf={<span>Motion spec</span>}
      />,
    );

    expect(screen.getByRole("link", { name: "Docs" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Engineering" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "RFCs" })).toBeInTheDocument();
    expect(screen.getByText("Motion spec")).toBeInTheDocument();
    expect(document.querySelector("[data-slot='breadcrumb-ellipsis']")).toBeNull();
  });

  it("collapses intermediate segments into an interactive overflow menu when deeper than 3", async () => {
    renderWithI18n(
      <BreadcrumbHeader
        segments={[
          { href: "/docs", label: "Docs" },
          { href: "/docs/clients", label: "Clients" },
          { href: "/docs/clients/olive", label: "Maison Olive" },
          { href: "/docs/clients/olive/campaigns", label: "Campaigns" },
        ]}
        leaf={<span>Final selects</span>}
      />,
    );

    expect(screen.getByRole("link", { name: "Docs" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Campaigns" })).toBeInTheDocument();
    expect(screen.getByText("Final selects")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Clients" })).toBeNull();

    const trigger = document.querySelector("[data-slot='breadcrumb-ellipsis']") as HTMLButtonElement;
    expect(trigger).not.toBeNull();
    fireEvent.click(trigger);

    expect(await screen.findByText("Clients")).toBeInTheDocument();
    expect(await screen.findByText("Maison Olive")).toBeInTheDocument();
  });
});
