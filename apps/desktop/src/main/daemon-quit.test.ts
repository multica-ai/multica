// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { createDaemonQuitHandler, needsNewApproval, type QuitActivity } from "./daemon-quit";

function setup() {
  const deps = {
    activity: vi.fn(async (): Promise<QuitActivity> => ({ runs: 1, environments: false })),
    update: vi.fn((): "manual" | "automatic" | undefined => undefined),
    confirm: vi.fn(async () => ({ confirmed: true, checkboxChecked: false })),
    skipIdleConfirmation: vi.fn(),
    loadPrefs: vi.fn(async () => ({ autoStop: true, confirmQuitWhenIdle: true })), pause: vi.fn(), resume: vi.fn(),
    stop: vi.fn(async (): Promise<QuitActivity | undefined> => undefined), confirmIgnore: vi.fn(async () => false), quit: vi.fn(),
  };
  const handler = createDaemonQuitHandler(deps);
  const request = () => { const event = { preventDefault: vi.fn() }; handler(event); return event; };
  return { deps, request };
}

describe("quit with daemon auto-stop", () => {
  it("synchronously blocks repeated quits until stopping finishes", async () => {
    const { deps, request } = setup();
    let finish!: () => void;
    deps.stop.mockReturnValue(new Promise((resolve) => { finish = () => resolve(undefined); }));
    expect(request().preventDefault).toHaveBeenCalledOnce();
    request();
    await vi.waitFor(() => expect(deps.stop).toHaveBeenCalledOnce());
    expect(deps.quit).not.toHaveBeenCalled();
    finish();
    await vi.waitFor(() => expect(deps.quit).toHaveBeenCalledOnce());
    expect(request().preventDefault).not.toHaveBeenCalled();
  });

  it.each([false, true])("only remembers an idle opt-out on acceptance (%s)", async (confirmed) => {
    const { deps, request } = setup();
    deps.activity.mockResolvedValue({ runs: 0, environments: false });
    deps.confirm.mockResolvedValue({ confirmed, checkboxChecked: true });
    request();
    request();
    await vi.waitFor(() => expect(confirmed ? deps.quit : deps.resume).toHaveBeenCalledOnce());
    expect(deps.confirm).toHaveBeenCalledOnce();
    expect(deps.skipIdleConfirmation).toHaveBeenCalledTimes(confirmed ? 1 : 0);
    expect(deps.stop).toHaveBeenCalledTimes(confirmed ? 1 : 0);
  });

  it.each([
    { runs: 2, environments: false }, { runs: 0, environments: true },
    { runs: 0, environments: null }, { runs: null, environments: false },
  ])("never skips new activity or uncertainty before stop: %o", async (activity) => {
    const { deps, request } = setup();
    deps.loadPrefs.mockResolvedValue({ autoStop: true, confirmQuitWhenIdle: false });
    deps.activity.mockResolvedValue({ runs: 0, environments: false });
    deps.stop.mockResolvedValue(activity);
    deps.confirm.mockResolvedValue({ confirmed: false, checkboxChecked: false });
    request();
    await vi.waitFor(() => expect(deps.resume).toHaveBeenCalledOnce());
    expect(deps.confirm).toHaveBeenCalledExactlyOnceWith(activity, true);
    expect(deps.stop).toHaveBeenCalledOnce();
    expect(deps.quit).not.toHaveBeenCalled();
  });

  it("skips only confirmed idle after opting out", async () => {
    const { deps, request } = setup();
    deps.loadPrefs.mockResolvedValue({ autoStop: false, confirmQuitWhenIdle: false });
    deps.activity.mockResolvedValue({ runs: 0, environments: false });
    request();
    await vi.waitFor(() => expect(deps.quit).toHaveBeenCalledOnce());
    expect(deps.confirm).not.toHaveBeenCalled();
  });

  it("cannot stop a foreign daemon even with auto-stop enabled", async () => {
    const { deps, request } = setup();
    const activity = { runs: 2, environments: false, external: true };
    deps.activity.mockResolvedValue(activity);
    request();
    await vi.waitFor(() => expect(deps.quit).toHaveBeenCalledOnce());
    expect(deps.confirm).toHaveBeenCalledWith(activity, false);
  });

  const idle = { runs: 0, environments: false };
  const busyNow = { runs: 1, environments: false };
  it.each([
    [idle, idle, false], [idle, busyNow, true], [idle, { runs: null, environments: null }, true],
    [busyNow, { runs: 3, environments: true }, false],
    [{ ...idle, absent: true }, idle, true], [{ ...idle, absent: true }, { ...idle, absent: true }, false],
    [{ ...busyNow, external: true }, busyNow, true],
  ])("compares approval %o with %o", (approved, current, expected) => {
    expect(needsNewApproval(approved, current)).toBe(expected);
  });

  it.each([false, true])("defers a pending update once work appears (auto-stop %s)", async (autoStop) => {
    const { deps, request } = setup();
    deps.update.mockReturnValue("automatic");
    deps.loadPrefs.mockResolvedValue({ autoStop, confirmQuitWhenIdle: true });
    deps.activity.mockResolvedValue(idle);
    deps.stop.mockResolvedValueOnce(busyNow);
    request();
    await vi.waitFor(() => expect(deps.quit).toHaveBeenCalledExactlyOnceWith(false));
    expect(deps.confirm.mock.calls).toEqual([[idle, true], [busyNow, autoStop]]);
    expect(deps.stop.mock.calls).toEqual(autoStop ? [[idle, true], [busyNow, false]] : [[idle, true]]);
  });

  it("does not install over a daemon whose stop was ignored", async () => {
    const { deps, request } = setup();
    deps.update.mockReturnValue("automatic");
    deps.activity.mockResolvedValue(idle);
    deps.stop.mockRejectedValue(new Error("still alive"));
    deps.confirmIgnore.mockResolvedValue(true);
    request();
    await vi.waitFor(() => expect(deps.quit).toHaveBeenCalledExactlyOnceWith(false));
    expect(deps.stop).toHaveBeenCalledOnce();
  });

  it("does not add an idle prompt to explicit restart", async () => {
    const { deps, request } = setup();
    deps.update.mockReturnValue("manual");
    deps.activity.mockResolvedValue({ runs: 0, environments: false });
    request();
    await vi.waitFor(() => expect(deps.quit).toHaveBeenCalledOnce());
    expect(deps.confirm).not.toHaveBeenCalled();
  });

  it("preserves the daemon when auto-stop is disabled", async () => {
    const { deps, request } = setup();
    deps.loadPrefs.mockResolvedValue({ autoStop: false, confirmQuitWhenIdle: true });
    request();
    await vi.waitFor(() => expect(deps.quit).toHaveBeenCalledOnce());
    expect(deps.pause).not.toHaveBeenCalled();
    expect(deps.stop).not.toHaveBeenCalled();
  });

  it("resumes normal use when the task warning is cancelled", async () => {
    const { deps, request } = setup();
    deps.confirm.mockResolvedValue({ confirmed: false, checkboxChecked: false });
    request();
    await vi.waitFor(() => expect(deps.resume).toHaveBeenCalledWith(true));
    expect(deps.quit).not.toHaveBeenCalled();
    expect(deps.confirmIgnore).not.toHaveBeenCalled();
  });

  it.each([false, true])("only quits after a stop failure when ignore is %s", async (ignore) => {
    const { deps, request } = setup();
    const error = new Error("OS refused termination");
    deps.stop.mockRejectedValue(error);
    deps.confirmIgnore.mockResolvedValue(ignore);
    request();
    await vi.waitFor(() => expect(deps.confirmIgnore).toHaveBeenCalledWith(error));
    await vi.waitFor(() => expect(ignore ? deps.quit : deps.resume).toHaveBeenCalledOnce());
    if (ignore) expect(deps.resume).not.toHaveBeenCalled();
    else {
      expect(deps.resume).toHaveBeenCalledWith(false);
      expect(deps.quit).not.toHaveBeenCalled();
    }
  });
});
