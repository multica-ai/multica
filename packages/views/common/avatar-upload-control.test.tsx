// @vitest-environment jsdom

import { act, cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderWithI18n } from "../test/i18n";

const listAgents = vi.hoisted(() => vi.fn());
const uploadMock = vi.hoisted(() => vi.fn());
const toastError = vi.hoisted(() => vi.fn());
const toastSuccess = vi.hoisted(() => vi.fn());
const cropDismiss = vi.hoisted(() => ({ request: (_open: boolean) => {} }));

vi.mock("sonner", () => ({
  toast: { error: toastError, success: toastSuccess },
}));

vi.mock("@multica/core/api", () => ({
  api: { listAgents, getBaseUrl: () => "https://api.test" },
}));

vi.mock("@multica/core/hooks/use-file-upload", () => ({
  useFileUpload: () => ({ upload: uploadMock }),
}));

// Stands in for the crop UI so the upload path is reachable without a real
// canvas; the cropping itself is covered by avatar-crop.test.ts.
vi.mock("./avatar-crop-dialog", () => ({
  AvatarCropDialog: ({
    open,
    onCropped,
    onOpenChange,
  }: {
    open: boolean;
    onCropped: (file: File) => void;
    onOpenChange: (open: boolean) => void;
  }) => {
    cropDismiss.request = onOpenChange;
    return open ? (
      <button type="button" onClick={() => onCropped(imageFile())}>
        crop
      </button>
    ) : null;
  },
}));

// Stands in for the text icon dialog the same way: one click hands over a
// generated PNG. The drawing itself is covered by text-avatar.test.ts.
vi.mock("./text-avatar-dialog", () => ({
  TextAvatarDialog: ({
    open,
    onGenerated,
  }: {
    open: boolean;
    onGenerated: (file: File) => void;
  }) =>
    open ? (
      <button
        type="button"
        onClick={() =>
          onGenerated(new File(["x"], "workspace-icon.png", { type: "image/png" }))
        }
      >
        generate
      </button>
    ) : null,
}));

// The storage-limit toast has its own tests; here every failure is ordinary.
vi.mock("../billing/storage-limit-notice", () => ({ useStorageLimitToast: () => () => false }));

import { AvatarUploadControl } from "./avatar-upload-control";

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

function imageFile() {
  return new File(["x"], "avatar.png", { type: "image/png" });
}

function openPicker() {
  fireEvent.click(screen.getByRole("button", { name: "Change avatar" }));
}

function fileInput(container: HTMLElement) {
  const input = container.querySelector<HTMLInputElement>('input[type="file"]');
  if (!input) throw new Error("file input not rendered");
  return input;
}

function spyOnFileDialog(container: HTMLElement) {
  return vi.spyOn(fileInput(container), "click").mockImplementation(() => {});
}

// Drives the whole image path: choose a file, then crop-and-save.
function uploadImage(container: HTMLElement) {
  fireEvent.change(fileInput(container), {
    target: { files: [imageFile()] },
  });
  fireEvent.click(screen.getByRole("button", { name: "crop" }));
}

describe("AvatarUploadControl", () => {
  it("reuses a visible workspace image once and leaves a failed save retryable", async () => {
    const url = "/api/avatars/test/workspaces/garden/seedling.png";
    listAgents.mockResolvedValue([
      { name: "Seedling", avatar_url: url },
      { name: "Duplicate", avatar_url: url },
      { name: "Other workspace", avatar_url: "/uploads/workspaces/other/icon.png" },
      { name: "Personal", avatar_url: "/uploads/users/person/icon.png" },
      { name: "Flower", avatar_url: "emoji:🌷" },
      { name: "External", avatar_url: "https://example.test/profile.jpg" },
    ]);
    const save = vi.fn().mockRejectedValueOnce(new Error("save failed")).mockResolvedValue(undefined);
    const client = new QueryClient();
    renderWithI18n(
      <QueryClientProvider client={client}>
        <AvatarUploadControl variant="agent" value={null} agentWorkspaceId="garden" onUploaded={save} />
      </QueryClientProvider>,
    );
    expect(listAgents).not.toHaveBeenCalled();
    openPicker();
    const choice = await screen.findByRole("button", { name: "Seedling" });
    expect(listAgents).toHaveBeenCalledWith({ workspace_id: "garden", include_archived: true });
    for (const name of ["Duplicate", "Flower", "External", "Personal", "Other workspace"]) {
      expect(screen.queryByRole("button", { name })).toBeNull();
    }
    fireEvent.click(choice);
    await waitFor(() => expect(save).toHaveBeenCalledWith(url));
    await waitFor(() => expect(screen.getByRole("button", { name: "Change avatar" }).hasAttribute("disabled")).toBe(false));
    openPicker();
    fireEvent.click(await screen.findByRole("button", { name: "Seedling" }));
    await waitFor(() => expect(save).toHaveBeenCalledTimes(2));
    expect(uploadMock).not.toHaveBeenCalled();
    client.clear();
  });

  // Without an emoji handler the control keeps its original single-purpose
  // shape: one click, one file dialog, no menu in between.
  it("goes straight to the file dialog when emoji is not offered", () => {
    const { container } = renderWithI18n(
      <AvatarUploadControl variant="agent" value={null} onUploaded={vi.fn()} />,
    );
    const openDialog = spyOnFileDialog(container);

    fireEvent.click(screen.getByRole("button", { name: "Change avatar" }));

    expect(openDialog).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("Upload image")).not.toBeInTheDocument();
  });

  it("offers both an image upload and emoji suggestions", async () => {
    renderWithI18n(
      <AvatarUploadControl
        variant="agent"
        value={null}
        onUploaded={vi.fn()}
        onEmojiSelected={vi.fn()}
      />,
    );

    openPicker();

    expect(
      await screen.findByRole("button", { name: "Upload image" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "🦊" })).toBeInTheDocument();
  });

  // The caller persists whatever it gets straight into `avatar_url`, so the
  // control has to emit the marker the renderers parse, not the bare emoji.
  it("emits the emoji marker value the server stores", async () => {
    const onEmojiSelected = vi.fn();
    renderWithI18n(
      <AvatarUploadControl
        variant="agent"
        value={null}
        onUploaded={vi.fn()}
        onEmojiSelected={onEmojiSelected}
      />,
    );

    openPicker();
    fireEvent.click(await screen.findByRole("button", { name: "🦊" }));

    await waitFor(() =>
      expect(onEmojiSelected).toHaveBeenCalledWith("emoji:🦊"),
    );
  });

  it("still reaches the file dialog through the picker", async () => {
    const { container } = renderWithI18n(
      <AvatarUploadControl
        variant="agent"
        value={null}
        onUploaded={vi.fn()}
        onEmojiSelected={vi.fn()}
      />,
    );
    const openDialog = spyOnFileDialog(container);

    openPicker();
    fireEvent.click(await screen.findByRole("button", { name: "Upload image" }));

    expect(openDialog).toHaveBeenCalledTimes(1);
  });

  it("marks the agent's current emoji as the selected suggestion", async () => {
    renderWithI18n(
      <AvatarUploadControl
        variant="agent"
        value="emoji:🚀"
        onUploaded={vi.fn()}
        onEmojiSelected={vi.fn()}
      />,
    );

    openPicker();

    expect(await screen.findByRole("button", { name: "🚀" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByRole("button", { name: "🦊" })).toHaveAttribute(
      "aria-pressed",
      "false",
    );
  });

  // An edit caller PATCHes on every pick. Two in flight at once are
  // last-one-to-arrive-wins on the server, so the user's newer choice can lose
  // to the older one and stick — the avatar has to be locked until the save
  // settles.
  it("locks the avatar until a pick has finished saving", async () => {
    let settle = () => {};
    const onEmojiSelected = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          settle = resolve;
        }),
    );
    renderWithI18n(
      <AvatarUploadControl
        variant="agent"
        value={null}
        onUploaded={vi.fn()}
        onEmojiSelected={onEmojiSelected}
      />,
    );

    openPicker();
    fireEvent.click(await screen.findByRole("button", { name: "🦊" }));

    const trigger = screen.getByRole("button", { name: "Change avatar" });
    await waitFor(() => expect(trigger).toBeDisabled());

    // A second pick must not even be reachable while the first is in flight.
    fireEvent.click(trigger);
    expect(screen.queryByText("Upload image")).not.toBeInTheDocument();
    expect(onEmojiSelected).toHaveBeenCalledTimes(1);

    await act(async () => settle());
    await waitFor(() => expect(trigger).not.toBeDisabled());
  });

  // The caller that performed the write reports its own failure and rethrows so
  // autosave can show a failed state; toasting here too would double it up.
  it("leaves a failed save to the caller that performed it", async () => {
    renderWithI18n(
      <AvatarUploadControl
        variant="agent"
        value={null}
        onUploaded={vi.fn()}
        onEmojiSelected={() => Promise.reject(new Error("nope"))}
      />,
    );

    openPicker();
    fireEvent.click(await screen.findByRole("button", { name: "🦊" }));

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Change avatar" })).not
        .toBeDisabled(),
    );
    expect(toastError).not.toHaveBeenCalled();
    expect(toastSuccess).not.toHaveBeenCalled();
  });

  it("leaves a failed image save to the caller too", async () => {
    uploadMock.mockResolvedValueOnce({ link: "https://cdn.test/a.png" });
    const { container } = renderWithI18n(
      <AvatarUploadControl
        variant="agent"
        value={null}
        onUploaded={() => Promise.reject(new Error("nope"))}
      />,
    );

    uploadImage(container);

    await waitFor(() => expect(uploadMock).toHaveBeenCalled());
    await waitFor(() => expect(toastSuccess).not.toHaveBeenCalled());
    expect(toastError).not.toHaveBeenCalled();
  });

  // The upload is the one failure this control owns — nothing else reports it.
  it("reports an upload failure itself", async () => {
    uploadMock.mockRejectedValueOnce(new Error("network down"));
    const { container } = renderWithI18n(
      <AvatarUploadControl variant="agent" value={null} onUploaded={vi.fn()} />,
    );

    uploadImage(container);

    await waitFor(() => expect(toastError).toHaveBeenCalledWith("network down"));
  });

  it("blocks dismissal before the upload busy state commits and releases it on failure", async () => {
    let rejectUpload!: (reason: Error) => void;
    uploadMock.mockImplementationOnce(() => {
      // A close request can reach the previous render's handler before busy
      // commits, while the cropper is handing off to the upload.
      cropDismiss.request(false);
      return new Promise((_, reject) => { rejectUpload = reject; });
    });
    const { container } = renderWithI18n(
      <AvatarUploadControl variant="agent" value={null} onUploaded={vi.fn()} />,
    );

    uploadImage(container);
    expect(uploadMock).toHaveBeenCalledTimes(1);
    const dialogStayedOpen = screen.queryByRole("button", { name: "crop" }) !== null;

    await act(async () => rejectUpload(new Error("network down")));
    expect(dialogStayedOpen).toBe(true);
    expect(toastError).toHaveBeenCalledWith("network down");
    act(() => cropDismiss.request(false));
    expect(screen.queryByRole("button", { name: "crop" })).not.toBeInTheDocument();
  });

  it("cannot be opened when the caller lacks edit permission", () => {
    renderWithI18n(
      <AvatarUploadControl
        variant="agent"
        value={null}
        disabled
        onUploaded={vi.fn()}
        onEmojiSelected={vi.fn()}
      />,
    );

    const trigger = screen.getByRole("button", { name: "Change avatar" });
    expect(trigger).toBeDisabled();
    fireEvent.click(trigger);
    expect(screen.queryByText("Upload image")).not.toBeInTheDocument();
  });

  it("offers a text icon only where it is enabled", async () => {
    const { container, unmount } = renderWithI18n(
      <AvatarUploadControl variant="user" value={null} onUploaded={vi.fn()} />,
    );
    const openDialog = spyOnFileDialog(container);
    fireEvent.click(screen.getByRole("button", { name: "Change avatar" }));
    expect(openDialog).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("Text icon")).not.toBeInTheDocument();
    unmount();

    renderWithI18n(
      <AvatarUploadControl
        variant="workspace"
        value={null}
        onUploaded={vi.fn()}
        textIconEnabled
      />,
    );
    openPicker();
    expect(
      await screen.findByRole("button", { name: "Upload image" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Text icon" })).toBeInTheDocument();
    // Emoji stays off unless its own handler is passed.
    expect(screen.queryByText("Emoji")).not.toBeInTheDocument();
  });

  it("saves a text icon through the same upload path as an image", async () => {
    uploadMock.mockResolvedValueOnce({ link: "https://cdn.test/icon.png" });
    const onUploaded = vi.fn();
    renderWithI18n(
      <AvatarUploadControl
        variant="workspace"
        name="acme-a"
        value="https://cdn.test/old.png"
        onUploaded={onUploaded}
        textIconEnabled
      />,
    );

    openPicker();
    fireEvent.click(await screen.findByRole("button", { name: "Text icon" }));
    fireEvent.click(screen.getByRole("button", { name: "generate" }));

    await waitFor(() =>
      expect(onUploaded).toHaveBeenCalledWith("https://cdn.test/icon.png"),
    );
    const uploaded = uploadMock.mock.calls[0]![0] as File;
    expect(uploaded.type).toBe("image/png");
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith("Avatar updated"));
    expect(screen.queryByRole("button", { name: "generate" })).not.toBeInTheDocument();
  });
});
