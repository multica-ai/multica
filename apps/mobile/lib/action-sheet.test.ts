// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import { showActionSheet, subscribeActionSheet } from "./action-sheet";

const rn = vi.hoisted(() => ({
  os: "ios" as "ios" | "android",
  showActionSheetWithOptions: vi.fn(),
}));

vi.mock("react-native", () => ({
  Platform: {
    get OS() {
      return rn.os;
    },
  },
  ActionSheetIOS: {
    showActionSheetWithOptions: rn.showActionSheetWithOptions,
  },
}));

describe("showActionSheet", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    rn.os = "ios";
  });

  it("delegates to ActionSheetIOS on iOS", () => {
    const callback = vi.fn();
    const options = {
      options: ["Edit", "Delete", "Cancel"],
      cancelButtonIndex: 2,
      destructiveButtonIndex: 1,
    };

    showActionSheet(options, callback);

    expect(rn.showActionSheetWithOptions).toHaveBeenCalledExactlyOnceWith(
      options,
      callback,
    );
  });

  it("dispatches to subscribed Android sheet host on Android", () => {
    rn.os = "android";
    const listener = vi.fn();
    const unsubscribe = subscribeActionSheet(listener);
    const callback = vi.fn();
    const options = {
      options: ["Reply", "Copy", "Delete", "Cancel"],
      cancelButtonIndex: 3,
      destructiveButtonIndex: 2,
    };

    showActionSheet(options, callback);
    unsubscribe();

    expect(rn.showActionSheetWithOptions).not.toHaveBeenCalled();
    expect(listener).toHaveBeenCalledExactlyOnceWith({ options, callback });
  });
});
