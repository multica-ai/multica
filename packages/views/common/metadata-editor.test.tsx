import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { MetadataPanelSection } from "./metadata-editor";

const onWrite = vi.fn();

beforeEach(() => {
  onWrite.mockReset().mockResolvedValue({});
});

it("adds a key with a typed value and refuses an invalid key", async () => {
  renderWithI18n(<MetadataPanelSection metadata={{}} canWrite onWrite={onWrite} />);
  fireEvent.click(screen.getByRole("button", { name: "Add metadata" }));

  fireEvent.change(screen.getByLabelText("Value"), { target: { value: "2" } });
  fireEvent.change(screen.getByLabelText("Key"), { target: { value: "1 bad" } });
  expect(screen.getByText(/Start with a letter/)).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();

  fireEvent.change(screen.getByLabelText("Key"), { target: { value: "tier" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(screen.queryByLabelText("Key")).toBeNull());
  expect(onWrite).toHaveBeenCalledExactlyOnceWith({ key: "tier", value: 2 });
});

it("saves an edited value on blur, removes a key and restores a failed edit", async () => {
  renderWithI18n(<MetadataPanelSection metadata={{ team: "payments" }} canWrite onWrite={onWrite} />);
  const input = screen.getByLabelText("team");

  fireEvent.blur(input);
  expect(onWrite).not.toHaveBeenCalled();

  onWrite.mockRejectedValueOnce(new Error("offline"));
  fireEvent.change(input, { target: { value: "platform" } });
  fireEvent.blur(input);
  expect(onWrite).toHaveBeenLastCalledWith({ key: "team", value: "platform" });
  await waitFor(() => expect(input).toHaveValue("payments"));

  fireEvent.click(screen.getByRole("button", { name: "Remove team" }));
  expect(onWrite).toHaveBeenLastCalledWith({ key: "team", value: null });
});

it("shows values without controls to people who cannot edit", () => {
  renderWithI18n(<MetadataPanelSection metadata={{ team: "payments" }} canWrite={false} onWrite={onWrite} />);
  expect(screen.getByText("payments")).toBeInTheDocument();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.queryByRole("button", { name: /Add|Remove/ })).toBeNull();
});
