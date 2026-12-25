// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { User } from "../types";
import { confirmLayoutTourDue, isLayoutTourDue, markLayoutTourSeen } from "./index";

const api = vi.hoisted(() => ({ getMe: vi.fn(), markLayoutTourSeen: vi.fn() }));
const auth = vi.hoisted(() => {
  const state = {
    user: null as Partial<User> | null,
    setUser: (user: Partial<User> | null) => {
      state.user = user;
    },
  };
  return state;
});
vi.mock("../api", () => ({ api }));
vi.mock("../auth", () => ({ useAuthStore: { getState: () => auth } }));

const SEEN = "2026-01-02T00:00:00Z";

beforeEach(() => {
  vi.resetAllMocks();
  auth.user = { id: "ada", layout_tour_seen_at: null };
});

describe("layout tour marker", () => {
  it("is due only when the server tracks it and has nothing recorded", () => {
    expect(isLayoutTourDue({ layout_tour_seen_at: null })).toBe(true);
    expect(isLayoutTourDue({ layout_tour_seen_at: SEEN })).toBe(false);
    expect(isLayoutTourDue({})).toBe(false);
    expect(isLayoutTourDue(null)).toBe(false);
  });

  it("does not start when another device showed it after this session loaded", async () => {
    api.getMe.mockResolvedValue({ id: "ada", layout_tour_seen_at: SEEN });
    await expect(confirmLayoutTourDue()).resolves.toBe(false);
    expect(auth.user?.layout_tour_seen_at).toBe(SEEN);
  });

  it("stays seen in this session when saving fails", async () => {
    api.markLayoutTourSeen.mockRejectedValue(new Error("offline"));
    await expect(markLayoutTourSeen()).rejects.toThrow("offline");
    expect(isLayoutTourDue(auth.user as User)).toBe(false);
  });

  it("sends nothing when it is already seen", async () => {
    auth.user = { id: "ada", layout_tour_seen_at: SEEN };
    await markLayoutTourSeen();
    expect(api.markLayoutTourSeen).not.toHaveBeenCalled();
  });

  it("does not write onto an account that signed in meanwhile", async () => {
    api.getMe.mockImplementation(async () => {
      auth.user = { id: "bob", layout_tour_seen_at: null };
      return { id: "ada", layout_tour_seen_at: SEEN };
    });
    await confirmLayoutTourDue();
    expect(auth.user).toEqual({ id: "bob", layout_tour_seen_at: null });
  });
});
