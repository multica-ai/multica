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
  it("renders four plan cards (Free, Pro, Business, Scale), the Enterprise row below, and all five plans in the comparison table", () => {
    renderPricing();

    const planHeadings = screen
      .getAllByRole("heading", { level: 2 })
      .map((heading) => heading.textContent);
    expect(planHeadings).toEqual(["Free", "Pro", "Business", "Scale", "Compare plans", "Questions"]);

    expect(screen.getByText("Need SAML SSO, audit logs, or self-hosting?")).toBeInTheDocument();
    expect(screen.getByText("Enterprise · Annual contract")).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: "Contact sales" })[0]).toHaveAttribute("href", "/contact-sales");

    const table = screen.getByRole("table");
    const columnHeaders = within(table)
      .getAllByRole("columnheader")
      .map((cell) => cell.textContent)
      .filter(Boolean);
    expect(columnHeaders.slice(0, 5)).toEqual(["Free", "Pro", "Business", "Scale", "Enterprise"]);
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
    expect(screen.getByText("$299")).toBeInTheDocument();

    await user.click(monthlyRadio!);
    expect(monthlyRadio).toHaveAttribute("aria-checked", "true");
    expect(yearlyRadio).toHaveAttribute("aria-checked", "false");
    expect(screen.getByText("$15")).toBeInTheDocument();
    expect(screen.getByText("$30")).toBeInTheDocument();
    expect(screen.getByText("$375")).toBeInTheDocument();

    // Clicking the Save 20% badge inside Yearly selects annual billing.
    await user.click(within(yearlyRadio!).getByText("Save 20%"));
    expect(yearlyRadio).toHaveAttribute("aria-checked", "true");
    expect(screen.getByText("$12")).toBeInTheDocument();
    expect(screen.getByText("$24")).toBeInTheDocument();
    expect(screen.getByText("$299")).toBeInTheDocument();
  });

  it("computes totals by team size and switches the highlight from Business to Scale when Scale is cheaper", async () => {
    const user = userEvent.setup();
    const { container } = renderPricing();

    const card = (id: string) => container.querySelector(`[data-plan='${id}']`) as HTMLElement;

    // Default 1 member: Business highlighted, Scale not highlighted.
    expect(card("business")).toHaveAttribute("data-featured", "true");
    expect(card("scale")).not.toHaveAttribute("data-featured");

    // 5 members yearly: Pro $60, Business $120, Scale $299; Business still highlighted.
    await user.click(screen.getByRole("button", { name: "5" }));
    expect(within(card("pro")).getByText("$60")).toBeInTheDocument();
    expect(within(card("business")).getByText("$120")).toBeInTheDocument();
    expect(within(card("scale")).getByText("$299")).toBeInTheDocument();
    expect(card("business")).toHaveAttribute("data-featured", "true");
    expect(card("scale")).not.toHaveAttribute("data-featured");
    expect(within(card("free")).getByText("Free supports up to 2 members")).toBeInTheDocument();

    // The typed team size drives the same comparison: Business stays cheaper
    // at 12 members, Scale takes over at 13 (the threshold the FAQ states).
    const sizeInput = screen.getByRole("spinbutton", { name: "Number of team members" });
    await user.clear(sizeInput);
    await user.type(sizeInput, "12");
    expect(within(card("business")).getByText("$288")).toBeInTheDocument();
    expect(card("business")).toHaveAttribute("data-featured", "true");
    await user.click(screen.getByRole("button", { name: "Increase team size" }));
    expect(within(card("business")).getByText("$312")).toBeInTheDocument();
    expect(card("scale")).toHaveAttribute("data-featured", "true");

    // 30 members yearly (MUL-11768 acceptance criterion): Pro $360, Business $720, Scale $299; Scale highlighted.
    await user.click(screen.getByRole("button", { name: "30" }));
    expect(within(card("pro")).getByText("$360")).toBeInTheDocument();
    expect(within(card("business")).getByText("$720")).toBeInTheDocument();
    expect(within(card("scale")).getByText("$299")).toBeInTheDocument();
    expect(within(card("scale")).getByText("Recommended")).toBeInTheDocument();
    expect(card("scale")).toHaveAttribute("data-featured", "true");
    expect(card("business")).not.toHaveAttribute("data-featured");
    expect(card("pro")).not.toHaveAttribute("data-featured");
    expect(within(card("scale")).getByText("$209.30 / month in your first year")).toBeInTheDocument();
    expect(within(card("pro")).getByText("$252 / month in your first year")).toBeInTheDocument();

    // 30 members monthly: Pro $450, Business $900, Scale $375; Scale still highlighted.
    await user.click(screen.getByRole("radio", { name: "Monthly" }));
    expect(within(card("pro")).getByText("$450")).toBeInTheDocument();
    expect(within(card("business")).getByText("$900")).toBeInTheDocument();
    expect(within(card("scale")).getByText("$375")).toBeInTheDocument();
    expect(card("scale")).toHaveAttribute("data-featured", "true");
  });
});
