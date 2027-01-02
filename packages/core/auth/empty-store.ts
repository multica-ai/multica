import { create } from "zustand";
import type { User } from "../types";

/** Fallback read-only auth store for headless tests that do not register one. */
export const EMPTY_AUTH_STORE = create<{ user: User | null }>(() => ({
  user: null,
}));
