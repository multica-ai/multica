// @vitest-environment node
import { describe, expect, it } from "vitest";
import { quitConfirmationOptions, quitFailureOptions } from "./daemon-quit-dialogs";

describe("daemon quit dialog copy", () => {
  it.each([
    [{ runs: 1, environments: false }, "Quitting will interrupt 1 run on this device."],
    [{ runs: 3, environments: true }, "Quitting will interrupt 3 runs on this device."],
    [{ runs: 0, environments: true }, "Quitting may affect work in progress on this device."],
    [{ runs: null, environments: null }, "Quitting may affect work in progress on this device."],
    [{ runs: 0, environments: false }, "This device will stop accepting work."],
  ])("states one consequence when stopping with %o", (activity, detail) => {
    expect(quitConfirmationOptions("en-US", activity, true, "darwin")).toMatchObject({
      message: "Quit Multica?", detail, buttons: ["Cancel", "Quit"], defaultId: 0, cancelId: 0,
    });
  });

  it("uses the same sentence whenever work continues in the background", () => {
    for (const activity of [
      { runs: 0, environments: false }, { runs: 2, environments: true }, { runs: null, environments: null },
    ]) {
      expect(quitConfirmationOptions("en", activity, false).detail)
        .toBe("Multica will keep working in the background on this device.");
    }
  });

  it("omits the consequence when no daemon exists", () => {
    expect(quitConfirmationOptions("en", { runs: 0, environments: false, absent: true }, false).detail).toBeUndefined();
  });

  it.each([
    ["zh-CN", "退出 Multica"],
    ["zh-SG", "退出 Multica"],
    ["zh-Hant", "結束 Multica"],
    ["zh-TW", "結束 Multica"],
    ["zh-HK", "結束 Multica"],
    ["zh-MO", "結束 Multica"],
    ["ja-JP", "Multica を終了"],
    ["ko-KR", "Multica 종료"],
    ["fr-FR", "Quitter Multica"],
    ["es-ES", "Salir de Multica"],
    ["ru-RU", "Выйти из Multica"],
    ["", "Quit Multica"],
  ])("resolves OS language %s using the native menu locale policy", (language, title) => {
    const options = quitConfirmationOptions(language, { runs: 3, environments: false }, true);
    expect(options.title).toBe(title);
    expect(options.detail).toContain("3");
    expect(options.detail).not.toContain("Agent tasks");
  });

  it.each(["en", "zh-Hans", "zh-Hant", "ja", "ko", "fr", "es", "ru"])("distinguishes stopped and unconfirmed daemon states in %s", (language) => {
    const stopped = quitFailureOptions(language, true, "darwin");
    const unknown = quitFailureOptions(language, false, "darwin");
    expect(stopped.message).not.toEqual(unknown.message);
    expect(stopped.detail).not.toEqual(unknown.detail);
    expect(stopped).toMatchObject({ defaultId: 0, cancelId: 0 });
    expect(unknown.buttons).toEqual(stopped.buttons);
  });

  it("offers opt-out only for verified idle", () => {
    const idle = { runs: 0, environments: false };
    expect(quitConfirmationOptions("en", idle, false, "darwin")).toMatchObject({
      checkboxLabel: "Don’t ask when idle", checkboxChecked: false, defaultId: 0, cancelId: 0,
    });
    for (const environments of [true, null]) {
      expect(quitConfirmationOptions("en", { runs: 0, environments }, true).checkboxLabel).toBeUndefined();
    }
  });

  it("puts the confirming button first on Windows and still defaults to Cancel", () => {
    const activity = { runs: 1, environments: false };
    expect(quitConfirmationOptions("en", activity, true, "win32")).toMatchObject({
      buttons: ["Quit", "Cancel"], defaultId: 1, cancelId: 1, noLink: true,
    });
    expect(quitFailureOptions("en", true, "win32")).toMatchObject({
      buttons: ["Ignore and quit", "Cancel quit"], defaultId: 1, cancelId: 1, noLink: true,
    });
    expect(quitConfirmationOptions("en", activity, true, "linux").buttons).toEqual(["Cancel", "Quit"]);
  });

  it("explains the resulting cancellation state without asserting an unconfirmed kill", () => {
    expect(quitFailureOptions("en", true)).toMatchObject({
      message: "The daemon has stopped, but its runs could not be confirmed to have exited.",
      detail: expect.stringContaining("the daemon remains stopped"),
    });
    expect(quitFailureOptions("en", false)).toMatchObject({
      message: "Could not confirm whether the daemon and its runs have stopped.",
      detail: expect.stringContaining("automatic daemon restart disabled"),
    });
  });
});
