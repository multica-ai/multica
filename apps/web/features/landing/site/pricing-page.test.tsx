import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { LocaleProvider } from "../i18n";
import { PricingPage } from "./pricing-page";

vi.mock("@multica/core/analytics", () => ({
  captureEvent: vi.fn(),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: null }) => unknown) => selector({ user: null }),
}));

vi.mock("next/navigation", () => ({
  usePathname: () => "/pricing",
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
  useSearchParams: () => new URLSearchParams(),
}));

vi.mock("./site-page", () => ({
  SitePage: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  CtaBand: () => null,
}));

function renderPricing() {
  return render(
    <LocaleProvider initialLocale="en">
      <PricingPage />
    </LocaleProvider>,
  );
}

describe("PricingPage", () => {
  it("renders the three paid plan cards, the compact Free strip, and all four plans in the comparison table", () => {
    renderPricing();

    const planHeadings = screen
      .getAllByRole("heading", { level: 2 })
      .map((heading) => heading.textContent);
    expect(planHeadings).toEqual(["Pro", "Business", "Enterprise", "Compare plans", "Questions"]);

    expect(screen.getByText("Just getting started?")).toBeInTheDocument();
    expect(screen.getByText("Free · $0 forever")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Start for free" })).toHaveAttribute("href", "/login");

    const table = screen.getByRole("table");
    const columnHeaders = within(table)
      .getAllByRole("columnheader")
      .map((cell) => cell.textContent)
      .filter(Boolean);
    expect(columnHeaders.slice(0, 4)).toEqual(["Free", "Pro", "Business", "Enterprise"]);
  });

  it("embeds the Save 20% badge inside the Yearly radio option and switches prices cleanly", async () => {
    const user = userEvent.setup();
    renderPricing();

    const group = screen.getByRole("radiogroup", { name: "Billing period" });
    const radios = within(group).getAllByRole("radio");
    expect(radios).toHaveLength(2);
    expect(group.children).toHaveLength(2);

    const [monthlyRadio, yearlyRadio] = radios;
    expect(monthlyRadio).toHaveTextContent("Monthly");
    expect(yearlyRadio).toHaveTextContent("Yearly");
    expect(within(yearlyRadio!).getByText("Save 20%")).toBeInTheDocument();
    expect(yearlyRadio).toHaveAttribute("aria-checked", "true");
    expect(screen.getByText("$12")).toBeInTheDocument();
    expect(screen.getByText("$24")).toBeInTheDocument();

    await user.click(monthlyRadio!);
    expect(monthlyRadio).toHaveAttribute("aria-checked", "true");
    expect(yearlyRadio).toHaveAttribute("aria-checked", "false");
    expect(screen.getByText("$15")).toBeInTheDocument();
    expect(screen.getByText("$30")).toBeInTheDocument();

    // Clicking the Save 20% badge inside Yearly selects annual billing.
    await user.click(within(yearlyRadio!).getByText("Save 20%"));
    expect(yearlyRadio).toHaveAttribute("aria-checked", "true");
    expect(screen.getByText("$12")).toBeInTheDocument();
    expect(screen.getByText("$24")).toBeInTheDocument();
  });
});
