import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "@multica/core/api";
import { configureShortcutPlatform } from "@multica/core/shortcuts";
import { renderWithI18n } from "../../test/i18n";
import { WakeupCreate } from "./wakeup-create";

const create = vi.fn();
let assigneeAgent = "emacs";
const authState = { user: { id: "user-j" } as { id: string; chinese_holiday_calendar?: boolean | null } };
const shared = { owner_id: "user-o", permission_mode: "public_to", invocation_targets: [{ target_type: "workspace", target_id: null }] };
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign((select: (s: typeof authState) => unknown) => select(authState), {
    getState: () => authState,
  }),
}));
vi.mock("./wakeup-condition-names", () => ({
  useConditionNames: () => ({ status: (key: string) => key, label: () => undefined, property: () => undefined, actor: (_type: string, id: string) => id }),
}));
vi.mock("@multica/core/issues", () => ({
  useCreateIssueWakeup: () => ({ mutateAsync: create, isPending: false }),
  childIssuesOptions: () => ({ queryKey: ["children"] }),
  issueDetailOptions: () => ({ queryKey: ["issue-detail"] }),
}));
const calendarProbe = vi.hoisted(() => ({
  requests: 0,
  result: {
    isSuccess: true,
    isError: false,
    data: { status: "ok", coverage_end: "2026-12-31" } as
      | { status: string; coverage_end: string | null }
      | undefined,
  },
}));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: ({ queryKey }: { queryKey: unknown[] }) => {
    const key = JSON.stringify(queryKey);
    if (key.includes("holiday-calendar")) {
      calendarProbe.requests += 1;
      return calendarProbe.result;
    }
    return {
      data: key.includes("members")
        ? [{ user_id: "user-j", name: "Jiayuan", role: "admin" }]
        : key.includes("issue-detail")
          ? { id: "issue", assignee_type: "agent", assignee_id: assigneeAgent }
          : [
            { id: "emacs", name: "Emacs", archived_at: null, runtime_id: "rt", ...shared },
            { id: "grok", name: "Grok", archived_at: null, runtime_id: "rt", ...shared },
            // Someone else's private agent: even a workspace admin may not run it.
            { id: "secret", name: "Secret", archived_at: null, runtime_id: "rt", owner_id: "user-o", permission_mode: "private", invocation_targets: [] },
          ],
    };
  },
}));
vi.mock("@multica/core/agents", () => ({ isAgentRuntimeBound: () => true }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => <span /> }));
vi.mock("../../common/use-viewing-timezone", () => ({ useViewingTimezone: () => "Asia/Shanghai" }));

async function renderForm(defaultAgentId = "emacs") {
  renderWithI18n(<WakeupCreate workspaceId="ws" issueId="issue" defaultAgentId={defaultAgentId} />, { locale: "zh-Hans" });
  fireEvent.click(screen.getByRole("button", { name: "新建唤醒" }));
  await screen.findByRole("form", { name: "新建唤醒" });
}

async function chooseCondition(label: string) {
  fireEvent.click(screen.getByRole("button", { name: /选择条件/ }));
  fireEvent.click(await screen.findByRole("menuitem", { name: new RegExp(label) }));
}

beforeEach(() => {
  assigneeAgent = "emacs";
  authState.user = { id: "user-j" };
  calendarProbe.requests = 0;
  calendarProbe.result = {
    isSuccess: true,
    isError: false,
    data: { status: "ok", coverage_end: "2026-12-31" },
  };
  create.mockReset().mockResolvedValue(undefined);
  // The send shortcut is the primary modifier + Enter; pin the platform so
  // Cmd means primary on every CI runner.
  configureShortcutPlatform("macos");
});
afterEach(() => configureShortcutPlatform(null));

describe("WakeupCreate", () => {
  it("opens on mount when asked and reports closing", async () => {
    const onOpenChange = vi.fn();
    renderWithI18n(
      <WakeupCreate workspaceId="ws" issueId="issue" defaultAgentId="emacs" defaultOpen onOpenChange={onOpenChange} />,
      { locale: "zh-Hans" },
    );
    const form = await screen.findByRole("form", { name: "新建唤醒" });
    fireEvent.keyDown(form, { key: "Escape" });
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
  });

  it("opens again when revealed again before it unmounts", async () => {
    const view = (defaultOpen: boolean) => (
      <WakeupCreate workspaceId="ws" issueId="issue" defaultAgentId="emacs" defaultOpen={defaultOpen} />
    );
    const { rerender } = renderWithI18n(view(true), { locale: "zh-Hans" });
    fireEvent.keyDown(await screen.findByRole("form", { name: "新建唤醒" }), { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("form", { name: "新建唤醒" })).not.toBeInTheDocument());
    rerender(view(false));
    rerender(view(true));
    expect(await screen.findByRole("form", { name: "新建唤醒" })).toBeInTheDocument();
  });
});

describe("WakeupCreateForm", () => {
  it("says a reply wait for the assignee joins the run a comment already starts", async () => {
    await renderForm();
    await chooseCondition("有人回复");
    expect(screen.getByText(/Emacs 是负责人，成员发评论时本来就会被触发/)).toBeVisible();
  });

  it("says nothing when the rule wakes someone other than the assignee", async () => {
    assigneeAgent = "grok";
    await renderForm();
    await chooseCondition("有人回复");
    expect(screen.queryByText(/是负责人，成员发评论时本来就会被触发/)).toBeNull();
  });

  it("asks for a condition before creating anything", async () => {
    await renderForm();
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    expect(screen.getByRole("alert")).toHaveTextContent("请选择条件");
    expect(create).not.toHaveBeenCalled();
  });

  it("creates a reply wait for the assignee with a deadline and timeout action", async () => {
    await renderForm();
    await chooseCondition("有人回复");
    expect(screen.getByRole("radiogroup", { name: "触发次数" })).toBeVisible();
    expect(screen.getByRole("button", { name: /最多等待: 7 天/ })).toBeVisible();
    expect(screen.getByRole("button", { name: /超时后: 唤醒 Emacs 处理/ })).toBeVisible();
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "按回复继续实现阶段 2" } });
    fireEvent.click(screen.getByRole("radio", { name: "重复唤醒" }));
    // A repeating wait gets a cap on how many runs it may start.
    expect(screen.getByRole("button", { name: /最多触发: 20 次/ })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith({
        agent_id: "emacs",
        instruction: "按回复继续实现阶段 2",
        kind: "event",
        mode: "continuous",
        max_fires: 20,
        event_types: ["comment.created"],
        expires_in_seconds: 604800,
        on_timeout: "wake",
      }),
    );
    await waitFor(() => expect(screen.queryByRole("form", { name: "新建唤醒" })).toBeNull());
  });

  it("requires an agent when the issue has no agent assignee", async () => {
    await renderForm("");
    await chooseCondition("在某个时间");
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "看一下 CI" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    expect(screen.getByRole("alert")).toHaveTextContent("请选择要唤醒的智能体");
  });

  it("asks for an agent instead of preselecting an assignee this member cannot run", async () => {
    await renderForm("secret");
    expect(screen.getByRole("button", { name: /选择智能体/ })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: /选择智能体/ }));
    expect(await screen.findByText("Emacs")).toBeVisible();
    expect(screen.queryByText("Secret")).toBeNull();
    fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
    await chooseCondition("在某个时间");
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "看一下 CI" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    expect(screen.getByRole("alert")).toHaveTextContent("请选择要唤醒的智能体");
    expect(create).not.toHaveBeenCalled();
  });

  it("points an agent refusal at the agent and keeps the draft", async () => {
    create.mockRejectedValue(
      new ApiError("wakeup permission denied: the agent cannot be run", 403, "Forbidden", { code: "wakeup_agent_not_invocable" }),
    );
    await renderForm();
    await chooseCondition("在某个时间");
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "看一下 CI" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("你无权运行这个智能体");
    expect(screen.getByLabelText("唤醒后要做什么")).toHaveValue("看一下 CI");
    expect(screen.getByRole("form", { name: "新建唤醒" })).toBeVisible();
  });

  it("does not blame rule management for another refusal on create", async () => {
    create.mockRejectedValue(new ApiError("wakeup permission denied", 403, "Forbidden"));
    await renderForm();
    await chooseCondition("在某个时间");
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "看一下 CI" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("无法创建唤醒，请检查设置后重试。");
  });

  it("gives a recurring check an end date and no timeout choice", async () => {
    await renderForm();
    await chooseCondition("定期检查");
    expect(screen.getByLabelText("截止")).toBeVisible();
    expect(screen.queryByRole("radiogroup")).toBeNull();
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "巡检迁移任务" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(expect.objectContaining({ kind: "cron", cron_expression: "0 9 * * *", timezone: "Asia/Shanghai", mode: "continuous" })),
    );
  });

  it("keeps the draft and explains a capacity refusal", async () => {
    create.mockRejectedValue(new ApiError("full", 400, "Bad Request", { code: "wakeup_capacity_exceeded" }));
    await renderForm();
    await chooseCondition("在某个时间");
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "看一下 CI" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("已达上限");
    expect(screen.getByLabelText("唤醒后要做什么")).toHaveValue("看一下 CI");
    expect(screen.getByRole("form", { name: "新建唤醒" })).toBeVisible();
  });

  it("submits with Cmd+Enter", async () => {
    await renderForm();
    await chooseCondition("在某个时间");
    const input = screen.getByLabelText("唤醒后要做什么");
    fireEvent.change(input, { target: { value: "看一下 CI" } });
    fireEvent.keyDown(input, { key: "Enter", metaKey: true });
    await waitFor(() => expect(create).toHaveBeenCalledWith(expect.objectContaining({ kind: "at", mode: "once" })));
  });

  it("parses natural language custom wakeup times instead of native datetime-local", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    try {
      vi.setSystemTime(new Date(2026, 11, 20, 2, 18));
      await renderForm();
      await chooseCondition("在某个时间");
      fireEvent.click(screen.getByRole("button", { name: /在某个时间: 1 小时后/ }));
      fireEvent.click(await screen.findByRole("menuitemradio", { name: "自定义时间" }));

      const timeInput = screen.getByPlaceholderText("试试 monday 9am、下周三下午3点、2小时后...");
      fireEvent.change(timeInput, { target: { value: "下周三下午3点" } });
      fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "跟进进度" } });
      fireEvent.click(screen.getByRole("button", { name: /创建/ }));

      await waitFor(() =>
        expect(create).toHaveBeenCalledWith(
          expect.objectContaining({
            kind: "at",
            mode: "once",
            at: new Date(2026, 11, 23, 15, 0).toISOString(),
          }),
        ),
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("restores custom time display when switching presets and blocks empty submission", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    try {
      vi.setSystemTime(new Date(2026, 11, 20, 2, 18));
      const user = userEvent.setup();
      await renderForm();
      await chooseCondition("在某个时间");
      await user.click(screen.getByRole("button", { name: /在某个时间: 1 小时后/ }));
      await user.click(await screen.findByRole("menuitemradio", { name: "自定义时间" }));

      const timeInput = screen.getByPlaceholderText("试试 monday 9am、下周三下午3点、2小时后...");
      fireEvent.change(timeInput, { target: { value: "fri 3pm" } });

      // Switch to 1h preset and back to custom — saved draft value must display again.
      await user.click(screen.getByRole("button", { name: /在某个时间: 自定义时间/ }));
      await user.click(await screen.findByRole("menuitemradio", { name: "1 小时后" }));
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("试试 monday 9am、下周三下午3点、2小时后...")).toBeNull(),
      );
      await user.click(screen.getByRole("button", { name: /在某个时间: 1 小时后/ }));
      await user.click(await screen.findByRole("menuitemradio", { name: "自定义时间" }));

      const restoredInput = await screen.findByPlaceholderText("试试 monday 9am、下周三下午3点、2小时后...");
      expect((restoredInput as HTMLInputElement).value).toMatch(/12月25日|Dec 25/);

      // Clearing the input must also clear draft.atCustom and reject submission.
      fireEvent.change(restoredInput, { target: { value: "" } });
      fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "跟进进度" } });
      fireEvent.click(screen.getByRole("button", { name: /创建/ }));
      expect(screen.getByRole("alert")).toHaveTextContent("请选择未来的时间。");
      expect(create).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("platform conditions in the form", () => {
  it("groups conditions by what they wait for", async () => {
    await renderForm();
    fireEvent.click(screen.getByRole("button", { name: /选择条件/ }));
    for (const label of ["字段变为某个值", "子任务完成", "关联 PR 状态变化", "其他任务的状态变化"]) {
      expect(await screen.findByRole("menuitem", { name: new RegExp(label) })).toBeVisible();
    }
    for (const group of ["协作", "运行与子任务", "关联"]) expect(screen.getByText(group)).toBeVisible();
  });

  it("creates a sub-issue wait that the platform checks", async () => {
    await renderForm();
    await chooseCondition("子任务完成");
    expect(screen.getByRole("button", { name: /子任务完成: 全部子任务/ })).toBeVisible();
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "汇总子任务结果" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(
        expect.objectContaining({ kind: "event", mode: "once", condition: { type: "children_done" }, expires_in_seconds: 604800 }),
      ),
    );
    expect(create.mock.calls[0]![0]).not.toHaveProperty("event_types");
  });

  it("waits for a linked PR's CI by default and can wait for the merge instead", async () => {
    await renderForm();
    await chooseCondition("关联 PR 状态变化");
    fireEvent.click(screen.getByRole("button", { name: /关联 PR 状态变化: CI 结束/ }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name: "合并" }));
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "发布" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(expect.objectContaining({ condition: { type: "pull_request", event: "merged" } })),
    );
  });

  it("asks for the value a field has to reach", async () => {
    await renderForm();
    await chooseCondition("字段变为某个值");
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "继续" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    expect(screen.getByRole("alert")).toHaveTextContent("请选择一个值");
    expect(create).not.toHaveBeenCalled();
  });
});

describe("recurrence time and calendar forms", () => {
  async function chooseRecurrence(label: string | RegExp) {
    fireEvent.click(screen.getByRole("button", { name: /重复频率/ }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name: label }));
  }

  function typeTime(hh: string, mm: string) {
    const hour = screen.getByLabelText("小时（0–23）");
    for (const digit of hh) fireEvent.keyDown(hour, { key: digit });
    const minute = screen.getByLabelText("分钟（0–59）");
    for (const digit of mm) fireEvent.keyDown(minute, { key: digit });
  }

  it("keeps three recurrences and never requests the calendar when the preference is unset", async () => {
    await renderForm();
    await chooseCondition("定期检查");
    fireEvent.click(screen.getByRole("button", { name: /重复频率/ }));
    expect(await screen.findByRole("menuitemradio", { name: "工作日" })).toBeVisible();
    expect(screen.queryByRole("menuitemradio", { name: /工作日（含调休）/ })).toBeNull();
    expect(screen.queryByRole("menuitemradio", { name: /节假日（含调休）/ })).toBeNull();
    fireEvent.click(screen.getByRole("menuitemradio", { name: "工作日" }));
    expect(screen.getByLabelText("小时（0–23）")).toBeVisible();
    expect(calendarProbe.requests).toBe(0);
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "巡检" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    await waitFor(() => expect(create).toHaveBeenCalledWith(expect.objectContaining({ kind: "cron" })));
    expect(create.mock.calls[0]![0]).not.toHaveProperty("calendar");
  });

  it("offers the two calendar forms with hints and shows the coverage row when enabled", async () => {
    authState.user = { id: "user-j", chinese_holiday_calendar: true };
    await renderForm();
    await chooseCondition("定期检查");
    fireEvent.click(screen.getByRole("button", { name: /重复频率/ }));
    const workday = await screen.findByRole("menuitemradio", { name: /工作日（含调休）/ });
    expect(workday).toHaveTextContent("遇法定假日不执行；周末调休上班时照常执行。");
    expect(screen.getByRole("menuitemradio", { name: /节假日（含调休）/ })).toHaveTextContent(
      "仅在法定假日及连休休息日执行；调休上班的周末不执行。",
    );
    expect(screen.queryByRole("menuitemradio", { name: "工作日" })).toBeNull();
    fireEvent.click(workday);
    expect(await screen.findByRole("status", { name: "节假日数据覆盖状态" })).toHaveTextContent(
      /中国节假日数据已更新至/,
    );
    expect(screen.getByText("遇法定假日不执行；周末调休上班时照常执行。")).toBeVisible();
  });

  it("spends no calendar request on ordinary frequencies and hides the time pill for hourly", async () => {
    authState.user = { id: "user-j", chinese_holiday_calendar: true };
    await renderForm();
    await chooseCondition("定期检查");
    expect(screen.getByLabelText("小时（0–23）")).toBeVisible();
    expect(calendarProbe.requests).toBe(0);
    await chooseRecurrence("每小时");
    expect(screen.queryByLabelText("小时（0–23）")).toBeNull();
    expect(calendarProbe.requests).toBe(0);
    await chooseRecurrence(/工作日（含调休）/);
    expect(await screen.findByRole("status", { name: "节假日数据覆盖状态" })).toBeVisible();
    expect(calendarProbe.requests).toBeGreaterThan(0);
  });

  it("creates a calendar rule at the chosen time", async () => {
    authState.user = { id: "user-j", chinese_holiday_calendar: true };
    await renderForm();
    await chooseCondition("定期检查");
    await chooseRecurrence(/工作日（含调休）/);
    await screen.findByRole("status", { name: "节假日数据覆盖状态" });
    typeTime("14", "30");
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "巡检" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(
        expect.objectContaining({
          kind: "cron",
          cron_expression: "30 14 * * 1-5",
          calendar: "workday",
          timezone: "Asia/Shanghai",
          mode: "continuous",
        }),
      ),
    );
  });

  it("degrades a failed calendar query to the unavailable row without blocking create", async () => {
    authState.user = { id: "user-j", chinese_holiday_calendar: true };
    calendarProbe.result = { isSuccess: false, isError: true, data: undefined };
    await renderForm();
    await chooseCondition("定期检查");
    await chooseRecurrence(/工作日（含调休）/);
    expect(await screen.findByRole("status", { name: "节假日数据覆盖状态" })).toHaveTextContent(
      "暂时无法获取节假日数据，预览可能不准确。",
    );
    fireEvent.change(screen.getByLabelText("唤醒后要做什么"), { target: { value: "巡检" } });
    fireEvent.click(screen.getByRole("button", { name: /创建/ }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(expect.objectContaining({ calendar: "workday" })),
    );
  });

  it("hides calendar options when explicitly false", async () => {
    authState.user = { id: "user-j", chinese_holiday_calendar: false };
    await renderForm();
    await chooseCondition("定期检查");
    fireEvent.click(screen.getByRole("button", { name: /重复频率/ }));
    expect(await screen.findByRole("menuitemradio", { name: "工作日" })).toBeVisible();
    expect(screen.queryByRole("menuitemradio", { name: /工作日（含调休）/ })).toBeNull();
  });

  it("retains the selected weekdays option if the preference flips on mid-draft", async () => {
    authState.user = { id: "user-j", chinese_holiday_calendar: false };
    const { rerender } = renderWithI18n(
      <WakeupCreate workspaceId="ws" issueId="issue" defaultAgentId="emacs" defaultOpen />,
      { locale: "zh-Hans" },
    );
    await screen.findByRole("form", { name: "新建唤醒" });
    await chooseCondition("定期检查");
    fireEvent.click(screen.getByRole("button", { name: /重复频率/ }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name: "工作日" }));
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(screen.getByRole("button", { name: "重复频率: 工作日" })).toBeVisible();

    // Flip preference ON while keeping the same draft mounted.
    authState.user = { id: "user-j", chinese_holiday_calendar: true };
    rerender(<WakeupCreate workspaceId="ws" issueId="issue" defaultAgentId="emacs" defaultOpen />);
    const trigger = screen.getByRole("button", { name: "重复频率: 工作日" });
    expect(trigger).toHaveTextContent("工作日");

    fireEvent.click(trigger);
    expect(await screen.findByRole("menuitemradio", { name: /工作日（含调休）/ })).toBeVisible();
    expect(screen.getByRole("menuitemradio", { name: "工作日" })).toBeVisible();
    expect(screen.getByRole("menuitemradio", { name: /节假日（含调休）/ })).toBeVisible();
  });
});
