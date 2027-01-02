import { ActionSheetIOS, Platform } from "react-native";

export interface ActionSheetOptions {
  options: string[];
  cancelButtonIndex?: number;
  destructiveButtonIndex?: number;
  title?: string;
  message?: string;
}

export interface ActionSheetRequest {
  options: ActionSheetOptions;
  callback: (buttonIndex: number) => void;
}

type Listener = (request: ActionSheetRequest | null) => void;

const listeners = new Set<Listener>();

export function subscribeActionSheet(listener: Listener): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

/**
 * Cross-platform action sheet helper.
 *
 * Uses native `ActionSheetIOS` on iOS to preserve system chrome and haptics,
 * and dispatches to `ActionSheetHost` (mounted in the root layout) on Android
 * where `ActionSheetIOS` is unavailable and `Alert.alert` is limited to 3 buttons.
 */
export function showActionSheet(
  options: ActionSheetOptions,
  callback: (buttonIndex: number) => void,
): void {
  if (Platform.OS === "ios") {
    ActionSheetIOS.showActionSheetWithOptions(options, callback);
    return;
  }

  const request: ActionSheetRequest = { options, callback };
  for (const listener of listeners) {
    listener(request);
  }
}
