import SwiftUI

struct PhaseLabel: View {
  let run: Run
  var body: some View {
    HStack(spacing: 5) {
      if run.active {
        Image(systemName: run.status == "running" ? "waveform" : "clock")
      } else {
        Image(systemName: run.status == "completed" ? "checkmark" : "exclamationmark.circle")
      }
      Text(run.label)
    }.font(.subheadline).foregroundStyle(
      run.status == "failed"
        ? Color.red : run.status == "completed" ? .green : run.active ? .blue : .secondary)
  }
}

struct Elapsed: View {
  let run: Run
  var body: some View {
    if let date = run.startedAt?.timestamp {
      if let end = run.completedAt?.timestamp {
        Text(
          Duration.seconds(max(0, end.timeIntervalSince(date))).formatted(
            .time(pattern: .minuteSecond)))
      } else if run.status == "running" {
        Text(date, style: .timer).monospacedDigit().fixedSize()
      }
    }
  }
}

struct RunLink: View {
  let model: Discussion
  let run: Run
  var body: some View {
    Button {
      model.open(run.id)
    } label: {
      if !model.available(run) {
        Label(tr("Restricted run", "此运行不可访问"), systemImage: "lock").foregroundStyle(.secondary)
      } else {
        let agent = model.workspace.actor(run.agentId, "agent")
        HStack(spacing: 12) {
          Avatar(actor: agent, size: 38)
          VStack(alignment: .leading, spacing: 4) {
            HStack {
              Text(agent?.name ?? "").font(.headline)
              PhaseLabel(run: run)
            }
            if let summary = run.triggerSummary?.nonempty {
              Text(summary.cleaned).lineLimit(1).foregroundStyle(.secondary).font(.footnote)
            }
          }
          Spacer()
          Elapsed(run: run).font(.caption).foregroundStyle(.secondary)
          Image(systemName: "chevron.right").foregroundStyle(.secondary).font(.caption)
        }.frame(minHeight: 48).contentShape(Rectangle())
      }
    }.buttonStyle(.plain).disabled(model.busy).accessibilityIdentifier("run-" + run.id)
  }
}

struct RunList: View {
  let model: Discussion
  var body: some View {
    List {
      ForEach([true, false], id: \.self) { active in
        let list = model.runs.filter { $0.active == active }
        if !list.isEmpty {
          Section(active ? tr("Current", "当前") : tr("History", "历史")) {
            ForEach(list) { run in RunLink(model: model, run: run) }
          }
        }
      }
    }.listStyle(.plain).overlay {
      if model.runs.isEmpty {
        ContentUnavailableView(tr("No runs", "暂无执行记录"), systemImage: "clock")
      }
    }
  }
}

struct RunView: View {
  let model: Discussion
  let task: String
  @State private var action: String?
  @State private var pinned = true
  @State private var older = false
  @State private var focus = false
  var draft: Draft { model.draft(task) }
  var agent: Actor? { model.workspace.actor(model.current?.agentId, "agent") }
  var name: String { agent?.name ?? tr("Agent", "智能体") }
  func back() {
    model.open(nil)
    model.history = false
    model.scrollTo = "end"
  }
  var body: some View {
    if let run = model.current, model.available(run) {
      VStack(spacing: 0) {
        HStack(spacing: 12) {
          Avatar(actor: agent, size: 44)
          VStack(alignment: .leading, spacing: 5) {
            Text(name).font(.title2.bold())
            HStack {
              PhaseLabel(run: run)
              Elapsed(run: run).font(.caption).foregroundStyle(.secondary)
            }
          }
          Spacer()
          if run.active && !draft.locked && !model.cannotCancel.contains(task) {
            Button(tr("Stop", "停止"), systemImage: "stop.fill", role: .destructive) {
              action = "cancel"
            }
            .font(.subheadline).buttonStyle(.bordered).buttonBorderShape(.capsule)
            .disabled(model.busy || model.offline).accessibilityIdentifier("stop")
          }
        }.padding(.horizontal, 20).padding(.vertical, 16)
        Divider()
        timeline(run)
        Divider()
        VStack(alignment: .leading, spacing: 10) {
          if let error = model.error { Text(error).foregroundStyle(.red).font(.footnote) }
          footer(run)
        }.frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, 18).padding(
          .vertical, 12)
      }.alert(
        action == "cancel"
          ? tr("Stop \(name)’s run?", "停止 \(name) 的本轮运行？")
          : tr("Run \(name) again?", "让 \(name) 重新运行？"),
        isPresented: Binding(get: { action != nil }, set: { if !$0 { action = nil } }),
        presenting: action
      ) { kind in
        Button(
          kind == "cancel" ? tr("Stop run", "停止运行") : tr("Run again", "重新运行"),
          role: kind == "cancel" ? .destructive : nil
        ) {
          Task { await model.control(run, again: kind == "again") }
        }
        Button(tr("Cancel", "取消"), role: .cancel) {}
      } message: { kind in
        Text(
          kind == "cancel"
            ? tr("Existing changes remain. Other runs are unaffected.", "已产生的改动会保留，其他运行不受影响。")
            : tr(
              "A new run uses the original context and may incur usage.", "沿用原触发上下文，新运行可能产生额外用量。"))
      }.onChange(of: run.status) { _, _ in action = nil }
    } else {
      ContentUnavailableView {
        Label(tr("Run unavailable", "此运行不可访问"), systemImage: "lock")
      } actions: {
        Button(tr("Back to issue", "返回任务")) { back() }.accessibilityIdentifier("return")
      }
    }
  }
  func timeline(_ run: Run) -> some View {
    ScrollViewReader { reader in
      ScrollView {
        VStack(alignment: .leading, spacing: 18) {
          if let summary = run.triggerSummary?.nonempty {
            Text(summary.cleaned).font(.subheadline).foregroundStyle(.secondary)
          }
          if run.transcriptPurgedAt != nil {
            Label(tr("Log cleared", "执行日志已清除"), systemImage: "trash").foregroundStyle(.secondary)
          } else if model.steps.isEmpty && run.active {
            HStack {
              ProgressView()
              Text(run.status == "running" ? tr("Waiting for updates", "等待智能体响应") : run.label)
            }.font(.subheadline)
          } else {
            if model.steps.count > 12 && !older {
              Button(tr("Earlier steps", "显示之前的步骤")) { older = true }
            }
            ForEach(model.steps.suffix(older ? model.steps.count : 12)) { step in
              HStack(alignment: .top, spacing: 12) {
                Image(
                  systemName: step.complete
                    ? "checkmark.circle" : run.active ? "clock" : "minus.circle"
                ).foregroundStyle(.secondary)
                if let text = step.detail {
                  Text(text.cleaned).textSelection(.enabled)
                } else {
                  DisclosureGroup {
                    Text(
                      step.complete
                        ? tr("Tool finished", "工具已完成")
                        : run.active ? tr("Awaiting result", "等待工具返回") : tr("No result", "未收到结果")
                    ).font(.footnote).foregroundStyle(.secondary)
                  } label: {
                    Text(step.label).foregroundStyle(.primary)
                  }
                }
              }
            }
          }
          ForEach(model.comments.filter { $0.receipt(task) != nil || $0.sourceTaskId == task }) {
            comment in
            Divider()
            if let receipt = comment.receipt(task) {
              HStack {
                Avatar(actor: model.workspace.actor(comment.authorId, comment.authorType), size: 25)
                Text(tr("Added to this run", "追加到本轮")).font(.subheadline.bold())
              }
              Text(comment.content.cleaned)
              HStack {
                Text(receipt.label).foregroundStyle(
                  receipt.status == "failed" ? Color.red : .secondary)
                if receipt.mayRetry(run), comment.authorId == model.workspace.user.id,
                  comment.authorType == "member", !draft.locked, !model.cannotAdd.contains(task)
                {
                  Spacer()
                  Button(tr("Retry delivery", "重试送达")) {
                    Task { await model.supplement(run, retry: comment) }
                  }.disabled(model.busy || model.offline).accessibilityIdentifier("retry")
                }
              }.font(.footnote)
              if receipt.status == "failed"
                && (!run.active || receipt.failureReason == "turn_ended")
              {
                Text(
                  tr(
                    "The comment is still in the discussion. Reply there to continue.",
                    "原评论已留在讨论中。如需继续处理，请返回任务发起新回复。")
                ).foregroundStyle(.secondary).font(.footnote)
              }
            } else {
              Label(tr("Posted to discussion", "已发到讨论"), systemImage: "checkmark").font(
                .subheadline.bold())
              Text(comment.content.cleaned).textSelection(.enabled)
            }
          }
          if run.status == "completed"
            && !model.comments.contains(where: { $0.sourceTaskId == task })
          {
            Text(tr("No result comment received. Check the discussion.", "未收到结果评论，可返回任务查看讨论。"))
              .foregroundStyle(.secondary)
          }
          if run.status == "failed" {
            Text(tr("Run failed. Existing comments are saved.", "本轮运行失败。已有的评论会保留。"))
              .foregroundStyle(.red)
          }
          Color.clear.frame(height: 4).id("last")
        }.padding(20)
      }.trackEnd($pinned).onChange(of: model.steps.last?.id, initial: true) { _, _ in
        if pinned { reader.scrollTo("last", anchor: .bottom) }
      }
      .onChange(of: model.comments.last?.id) { _, _ in
        if pinned { reader.scrollTo("last", anchor: .bottom) }
      }
      .overlay(alignment: .bottom) {
        if !pinned {
          Button(tr("Latest", "回到最新"), systemImage: "arrow.down") {
            reader.scrollTo("last", anchor: .bottom)
          }
          .buttonStyle(.bordered).buttonBorderShape(.capsule).background(
            .regularMaterial, in: Capsule()
          ).padding()
        }
      }
    }
  }
  @ViewBuilder func footer(_ run: Run) -> some View {
    if draft.request != nil {
      Text(draft.text).lineLimit(3)
      Text(tr("Check with the same request to avoid duplicates.", "使用原请求核对，不会重复发表评论。")).font(
        .footnote
      ).foregroundStyle(.secondary)
      Button(tr("Check delivery", "用原请求核对")) { Task { await model.supplement(run) } }.buttonStyle(
        .borderedProminent
      ).disabled(model.busy || model.offline).accessibilityIdentifier("verify")
    } else if let pending = draft.pending {
      let checked = model.canUnlock(run)
      if checked {
        Text(
          pending == "cancel"
            ? tr(
              "Still running. Unlocking won’t send another stop request.", "本轮仍在运行。解锁不会再次发送停止请求。")
            : tr(
              "No new run found. Unlocking won’t resend the request. A delayed run may still start.",
              "暂未查到对应的新运行。解锁不会重发，原请求仍可能稍后生效。")
        ).font(.subheadline)
      } else {
        Text(tr("Result unconfirmed. Refresh before acting.", "结果待确认，请先刷新核对。")).font(.subheadline)
      }
      HStack {
        Button(
          ["again", "cancel"].contains(pending)
            ? tr("Refresh runs", "刷新执行记录") : tr("Check receipt", "刷新回执")
        ) {
          Task { await model.reconcile(run) }
        }.buttonStyle(.borderedProminent).accessibilityIdentifier("verify")
        if checked {
          Button(tr("Confirm unlock", "确认解锁")) { model.unlock(run) }
            .buttonStyle(.bordered).accessibilityIdentifier("unlock")
        }
      }.disabled(model.busy || model.offline)
    } else if run.canAdd && !model.cannotAdd.contains(task) {
      Text(tr("Add to \(name)’s run · visible in discussion", "追加给 \(name) · 也会显示在任务讨论中")).font(
        .footnote
      ).foregroundStyle(.secondary)
      Composer(
        text: Binding(
          get: { draft.text },
          set: {
            model.workspace.set(model.runKey(task), Draft(text: $0))
            model.error = nil
          }),
        disabled: model.offline || model.busy, hint: tr("Add instructions…", "补充本轮要求…"),
        focus: $focus
      ) {
        Task { await model.supplement(run) }
      }.disabled(model.busy)
    } else {
      if !draft.text.isEmpty {
        HStack {
          Text(tr("Unsent draft", "未发送的草稿")).bold()
          Spacer()
          Button(tr("Move to comment", "带回任务评论")) { model.carry(task) }.accessibilityIdentifier(
            "carry")
        }.font(.subheadline)
        Text(draft.text).lineLimit(3).textSelection(.enabled)
      }
      let others = model.others(run)
      let unconfirmed = !others.contains { $0.active }
      if run.status == "running" {
        Text(tr("This run can’t receive messages.", "本轮不可追加消息")).font(.footnote).foregroundStyle(
          .secondary)
      }
      if !others.isEmpty && !run.active {
        Text(
          unconfirmed
            ? tr("Another rerun needs verification.", "该智能体有一次重跑待核对。")
            : tr("This agent has another active run.", "该智能体已有其他运行")
        ).font(.footnote)
          .foregroundStyle(.secondary)
      }
      HStack {
        Button(tr("Back to issue", "返回任务")) { back() }.buttonStyle(.bordered)
          .accessibilityIdentifier("return")
        Spacer()
        if !others.isEmpty && !run.active {
          Button(unconfirmed ? tr("Check rerun", "核对重跑") : tr("View active run", "查看活动运行")) {
            if others.count == 1 {
              model.open(others.first?.id)
            } else {
              model.open(nil)
              model.history = true
            }
          }.buttonStyle(.borderedProminent).accessibilityIdentifier("active")
        } else if run.repeatable && !model.cannotRepeat.contains(task) {
          Button(tr("Run again", "重新运行")) { action = "again" }.buttonStyle(.borderedProminent)
            .disabled(model.offline).accessibilityIdentifier("again")
        }
      }.buttonBorderShape(.capsule).controlSize(.large).disabled(model.busy)
    }
  }
}
