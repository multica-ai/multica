// @vitest-environment jsdom

import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";
import ruCommon from "../../locales/ru/common.json";
import ruSettings from "../../locales/ru/settings.json";

const mockProvisionMembers = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", () => ({
  api: { provisionMembers: mockProvisionMembers },
}));

import { BulkMemberProvisionDialog } from "./bulk-member-provision-dialog";

const TEST_RESOURCES = {
  en: { common: enCommon, settings: enSettings },
  ru: { common: ruCommon, settings: ruSettings },
};

function renderDialog(onCompleted = vi.fn(), locale: "en" | "ru" = "en") {
  return render(
    <I18nProvider locale={locale} resources={TEST_RESOURCES}>
      <BulkMemberProvisionDialog
        workspaceId="workspace-1"
        open
        onOpenChange={vi.fn()}
        onCompleted={onCompleted}
      />
    </I18nProvider>,
  );
}

describe("BulkMemberProvisionDialog", () => {
  beforeEach(() => {
    mockProvisionMembers.mockReset();
  });

  it("previews a seed cohort and provisions normalized members without invitations", async () => {
    const onCompleted = vi.fn();
    mockProvisionMembers.mockResolvedValue({
      summary: {
        total: 2,
        created: 1,
        added: 0,
        already_member: 1,
        duplicate: 0,
        invalid: 0,
        failed: 0,
      },
      results: [
        { email: "alice@company.com", role: "member", status: "created" },
        { email: "bob@company.com", role: "member", status: "already_member" },
      ],
    });

    renderDialog(onCompleted);
    await userEvent.type(
      screen.getByRole("textbox", { name: /email addresses/i }),
      "Alice@Company.com\nbob@company.com",
    );

    expect(screen.getByText(/2 valid emails/i)).toBeInTheDocument();
    expect(screen.getByText(/no invitation emails/i)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /provision members/i }));

    await waitFor(() => {
      expect(mockProvisionMembers).toHaveBeenCalledWith("workspace-1", {
        entries: [
          { email: "alice@company.com", role: "member" },
          { email: "bob@company.com", role: "member" },
        ],
      });
    });
    expect(await screen.findByText(/2 members provisioned/i)).toBeInTheDocument();
    expect(onCompleted).toHaveBeenCalledTimes(1);
  });

  it("uses singular copy for a count of one", async () => {
    mockProvisionMembers.mockResolvedValue({
      summary: { total: 1, created: 1, added: 0, already_member: 0, duplicate: 0, invalid: 0, failed: 0 },
      results: [{ email: "seed@example.test", role: "member", status: "created" }],
    });
    renderDialog();
    await userEvent.type(screen.getByRole("textbox", { name: /email addresses/i }), "seed@example.test");
    expect(screen.getByText("1 valid email")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /provision members/i }));
    expect(await screen.findByText("1 member provisioned")).toBeInTheDocument();
  });

  it("does not describe an already-member result as a new addition in Russian", async () => {
    const onCompleted = vi.fn();
    mockProvisionMembers.mockResolvedValue({
      summary: { total: 1, created: 0, added: 0, already_member: 1, duplicate: 0, invalid: 0, failed: 0 },
      results: [{ email: "seed@example.test", role: "member", status: "already_member" }],
    });
    renderDialog(onCompleted, "ru");
    await userEvent.type(screen.getByRole("textbox"), "seed@example.test");
    await userEvent.click(screen.getByRole("button", { name: ruSettings.members.provision.submit }));
    expect(await screen.findByText("Успешно обработано: 1")).toBeInTheDocument();
    expect(screen.getByText("Добавлено: 0")).toBeInTheDocument();
    expect(onCompleted).toHaveBeenCalledTimes(1);
  });

  it("locks the draft while a request is pending", async () => {
    let resolve: (value: unknown) => void = () => {};
    mockProvisionMembers.mockReturnValue(new Promise((r) => { resolve = r; }));
    renderDialog();
    const textbox = screen.getByRole("textbox", { name: /email addresses/i });
    await userEvent.type(textbox, "seed@example.test");
    await userEvent.click(screen.getByRole("button", { name: /provision members/i }));

    expect(textbox).toBeDisabled();
    expect(screen.getByRole("combobox", { name: /role for this batch/i })).toBeDisabled();
    resolve({ summary: { total: 0 }, results: [] });
    await waitFor(() => expect(textbox).toBeEnabled());
  });

  it("labels the role selector", () => {
    renderDialog();
    expect(screen.getByRole("combobox", { name: /role for this batch/i })).toBeInTheDocument();
  });

  it("blocks submission when the list contains invalid emails", async () => {
    renderDialog();
    await userEvent.type(
      screen.getByRole("textbox", { name: /email addresses/i }),
      "valid@company.com\ninvalid",
    );

    expect(screen.getByText(/1 invalid email/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /provision members/i })).toBeDisabled();
    expect(mockProvisionMembers).not.toHaveBeenCalled();
  });

  it("keeps input and reports malformed responses instead of claiming success", async () => {
    const onCompleted = vi.fn();
    mockProvisionMembers.mockResolvedValue({ summary: { total: 0 }, results: [] });
    renderDialog(onCompleted);
    await userEvent.type(screen.getByRole("textbox", { name: /email addresses/i }), "seed@example.test");
    await userEvent.click(screen.getByRole("button", { name: /provision members/i }));
    expect(await screen.findByText(/unable to provision members/i)).toBeInTheDocument();
    expect(screen.getByRole("textbox")).toHaveValue("seed@example.test");
    expect(onCompleted).not.toHaveBeenCalled();
  });
});
