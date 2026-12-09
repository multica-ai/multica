import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { TrayPopoverState } from "../../../shared/daemon-tray";
import { TrayPopoverView } from "./tray-popover-app";

const NOW_MS = Date.parse("2026-12-09T14:15:00Z");

function makeState(overrides: Partial<TrayPopoverState> = {}): TrayPopoverState {
  return {
    appName: "Multica",
    locale: "zh-Hans",
    isDark: true,
    status: {
      state: "running",
      deviceName: "Jiayuans-MacBook-Pro.local",
      agents: ["claude", "codex"],
      activeTaskCount: 2,
    },
    activeCount: 2,
    activeTasks: [
      {
        taskId: "task-1",
        agentName: "Lambda",
        provider: "claude",
        kind: "issue",
        identifier: "MUL-10894",
        title: "优化 menu bar app",
        workspaceSlug: "multica-ai",
        path: "/multica-ai/issues/MUL-10894",
        phase: "running",
        startedAt: "2026-12-09T14:12:46Z",
      },
      {
        taskId: "task-2",
        agentName: "Emacs",
        provider: "codex",
        kind: "issue",
        identifier: "MUL-10887",
        title: "修复侧边栏滚动跳动",
        workspaceSlug: "multica-ai",
        path: "/multica-ai/issues/MUL-10887",
        phase: "waiting_local_directory",
        startedAt: "2026-12-09T14:14:06Z",
      },
    ],
    recentTasks: [],
    unreadInboxCount: 3,
    updateState: { status: "idle" },
    canStopTask: true,
    ...overrides,
  };
}

describe("TrayPopoverView", () => {
  it("renders active task details, elapsed time, waiting badge, and dispatches open/stop actions", () => {
    const onAction = vi.fn();
    render(
      <TrayPopoverView state={makeState()} nowMs={NOW_MS} onAction={onAction} />,
    );

    expect(screen.getByText("MUL-10894")).toBeInTheDocument();
    expect(screen.getByText("优化 menu bar app")).toBeInTheDocument();
    expect(screen.getAllByText("2m 14s").length).toBeGreaterThan(0);
    expect(screen.getByText("等待本地目录")).toBeInTheDocument();
    expect(screen.getByText("3 条未读")).toBeInTheDocument();

    fireEvent.click(screen.getByText("优化 menu bar app"));
    expect(onAction).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "open-task",
        task: expect.objectContaining({ taskId: "task-1" }),
      }),
    );

    const stopButtons = screen.getAllByRole("button", { name: "停止" });
    // First "停止" button belongs to task-1; footer "停止" is the last one.
    fireEvent.click(stopButtons[0]!);
    expect(onAction).toHaveBeenCalledWith({
      type: "stop-task",
      taskId: "task-1",
      workspaceSlug: "multica-ai",
    });
  });

  it("guards Stop Local Daemon behind an inline confirmation when tasks are active", () => {
    const onAction = vi.fn();
    render(
      <TrayPopoverView state={makeState()} nowMs={NOW_MS} onAction={onAction} />,
    );

    const stopButtons = screen.getAllByRole("button", { name: "停止" });
    const footerStop = stopButtons[stopButtons.length - 1]!;
    fireEvent.click(footerStop);

    // Must NOT stop immediately while tasks are active.
    expect(onAction).not.toHaveBeenCalledWith({ type: "stop-daemon" });
    expect(screen.getByRole("alert")).toHaveTextContent("当前有 2 个活跃任务正在执行");

    fireEvent.click(screen.getByRole("button", { name: "仍然停止" }));
    expect(onAction).toHaveBeenCalledWith({ type: "stop-daemon" });
  });

  it("shows idle state with recent runs, update strip, and hides inbox when 0 unread", () => {
    const onAction = vi.fn();
    render(
      <TrayPopoverView
        state={makeState({
          status: {
            state: "running",
            deviceName: "MacBook",
            agents: ["claude"],
            activeTaskCount: 0,
          },
          activeCount: 0,
          activeTasks: [],
          recentTasks: [
            {
              taskId: "r-1",
              agentName: "Emacs",
              provider: "claude",
              kind: "issue",
              identifier: "MUL-10879",
              title: "窗口主题同步修复",
              workspaceSlug: "multica-ai",
              path: "/multica-ai/issues/MUL-10879",
              phase: "completed",
              startedAt: "2026-12-09T14:10:00Z",
              completedAt: "2026-12-09T14:12:00Z",
              durationMs: 120_000,
            },
          ],
          unreadInboxCount: 0,
          updateState: { status: "downloaded", version: "0.14.4" },
        })}
        nowMs={NOW_MS}
        onAction={onAction}
      />,
    );

    expect(screen.getByText("当前空闲，暂无活跃任务")).toBeInTheDocument();
    expect(screen.getByText("MUL-10879")).toBeInTheDocument();
    expect(screen.getByText("3 分钟前")).toBeInTheDocument();
    expect(screen.queryByText("收件箱")).not.toBeInTheDocument();

    fireEvent.click(screen.getByText("Multica v0.14.4 已就绪"));
    expect(onAction).toHaveBeenCalledWith({ type: "install-update" });

    // Stopping when idle does not require confirmation.
    fireEvent.click(screen.getByRole("button", { name: "停止" }));
    expect(onAction).toHaveBeenCalledWith({ type: "stop-daemon" });
  });

  it("hides restart/stop and inbox on auth_expired and exposes overflow actions + Escape dismiss", () => {
    const onAction = vi.fn();
    const onDismiss = vi.fn();
    render(
      <TrayPopoverView
        state={makeState({
          status: { state: "auth_expired", deviceName: "MacBook" },
          activeCount: 0,
          activeTasks: [],
        })}
        nowMs={NOW_MS}
        onAction={onAction}
        onDismiss={onDismiss}
      />,
    );

    expect(screen.getByText("本机 Daemon 登录凭证已过期")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "重启" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "停止" })).not.toBeInTheDocument();
    expect(screen.queryByText("收件箱")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "更多操作" }));
    expect(screen.getByText("检查更新…")).toBeInTheDocument();
    expect(screen.getByText("退出 Multica")).toBeInTheDocument();

    // First Escape closes overflow menu; second Escape dismisses popover.
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByText("检查更新…")).not.toBeInTheDocument();
    expect(onDismiss).not.toHaveBeenCalled();

    fireEvent.keyDown(window, { key: "Escape" });
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });

  it("clears stopping state when stop-task fails and avoids duplicating identifier when title equals identifier", async () => {
    const onAction = vi.fn().mockResolvedValue(false);
    render(
      <TrayPopoverView
        state={makeState({
          activeCount: 1,
          activeTasks: [
            {
              taskId: "task-untitled",
              agentName: "Lambda",
              provider: "claude",
              kind: "issue",
              identifier: "MUL-10999",
              title: "MUL-10999",
              workspaceSlug: "other-ws",
              path: "/other-ws/issues/MUL-10999",
              phase: "running",
              startedAt: "2026-12-09T14:14:30Z",
            },
          ],
        })}
        nowMs={NOW_MS}
        onAction={onAction}
      />,
    );

    // Identifier must appear only once when title equals identifier.
    expect(screen.getAllByText("MUL-10999")).toHaveLength(1);

    const stopButtons = screen.getAllByRole("button", { name: "停止" });
    fireEvent.click(stopButtons[0]!);
    expect(onAction).toHaveBeenCalledWith({
      type: "stop-task",
      taskId: "task-untitled",
      workspaceSlug: "other-ws",
    });

    // When dispatch resolves false (404 / 403 / offline), the button recovers.
    await waitFor(() => {
      expect(screen.queryByText("停止中…")).not.toBeInTheDocument();
    });
    expect(screen.getAllByRole("button", { name: "停止" })[0]).not.toBeDisabled();
  });
});
