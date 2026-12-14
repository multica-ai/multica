import SwiftUI

struct Home: View {
  @Bindable var workspace: Workspace
  @Environment(Session.self) private var session
  @Environment(\.scenePhase) private var phase
  @State private var mine = false
  @State private var unreadOnly = false
  @State private var spaces = false
  @State private var compose = false
  @State private var detail: Discussion?
  @State private var notification: NotificationItem?
  var items: [NotificationItem] {
    workspace.notifications.filter { !unreadOnly || $0.read != true }
  }
  var body: some View {
    NavigationStack {
      VStack(spacing: 0) {
        HStack {
          Button {
            spaces = true
          } label: {
            Image("Brand").resizable().frame(width: 25, height: 25).clipShape(
              .rect(cornerRadius: 6))
            Text(workspace.space.name).font(.headline).lineLimit(1)
            Image(systemName: "chevron.down").font(.caption)
          }.foregroundStyle(.primary).accessibilityIdentifier("spaces")
          Spacer()
          Button {
            spaces = true
          } label: {
            Avatar(
              actor: Actor(key: workspace.user.id, type: "member", name: workspace.user.display))
          }
          .accessibilityLabel(tr("Account", "账户"))
        }.frame(minHeight: 48).padding(.horizontal, 21)
        HStack {
          Text(mine ? tr("My issues", "我的任务") : tr("Inbox", "收件箱")).font(.largeTitle.bold())
            .accessibilityAddTraits(.isHeader)
          Spacer()
          if !mine {
            Picker(tr("Filter", "筛选"), selection: $unreadOnly) {
              Text(tr("All", "全部")).tag(false)
              Text(tr("Unread", "未读") + (workspace.unread == 0 ? "" : " \(workspace.unread)")).tag(
                true)
            }.pickerStyle(.segmented).frame(maxWidth: 175).accessibilityIdentifier("filter")
          }
        }.padding(.horizontal, 21).padding(.vertical, 10)
        if mine {
          Picker(tr("Issues", "任务"), selection: $workspace.scope) {
            ForEach(Scope.allCases) { s in Text(s.label).tag(s) }
          }.pickerStyle(.segmented).padding(.horizontal, 20).padding(.bottom, 10)
        }
        if let message = workspace.problem {
          Button {
            Task { await workspace.refresh(mine, includePeople: true) }
          } label: {
            Label(message + " " + tr("Retry", "重试"), systemImage: "arrow.clockwise")
          }.font(.footnote).padding(6)
        }
        List {
          if mine, workspace.scope == .created, let row = workspace.created {
            Button {
              show(row.id)
            } label: {
              Label(
                tr("Created ", "已创建 ") + row.identifier + " · "
                  + (workspace.actor(row.assigneeId, row.assigneeType)?.name
                    ?? tr("Unassigned", "未指派")),
                systemImage: "checkmark.circle")
            }.font(.subheadline).accessibilityIdentifier("receipt")
          }
          if mine { issues } else { inbox }
        }
        .listStyle(.plain).id(mine ? workspace.scope.rawValue : String(unreadOnly))
        .overlay {
          if workspace.loading {
            ProgressView()
          } else if mine ? workspace.issues.isEmpty && workspace.created == nil : items.isEmpty {
            ContentUnavailableView(
              mine
                ? tr("No issues", "暂无任务")
                : unreadOnly ? tr("All caught up", "没有未读消息") : tr("No notifications", "暂无消息"),
              systemImage: mine ? "checklist" : "tray")
          }
        }.refreshable { await workspace.refresh(mine, includePeople: true) }
      }.toolbar(.hidden, for: .navigationBar)
        .safeAreaInset(edge: .bottom) { dock }
        .sheet(isPresented: $spaces) {
          NavigationStack { SpaceList() }.presentationDetents([.medium, .large])
        }
        .sheet(isPresented: $compose) {
          CreateIssue(workspace: workspace) { mine = true }.presentationDetents([.medium, .large])
        }
        .sheet(item: $notification) { item in
          ScrollView {
            VStack(alignment: .leading, spacing: 16) {
              Text(item.title).font(.title2.bold())
              Text(item.body ?? "")
            }.padding(24)
          }.presentationDetents([.medium, .large])
        }
        .navigationDestination(
          isPresented: Binding(get: { detail != nil }, set: { if !$0 { detail = nil } })
        ) {
          if let detail { Detail(model: detail) }
        }
        // Refresh on navigation and writes. Polling alone must not extend the session.
        .task(id: "\(mine)-\(detail?.id ?? "")-\(workspace.changes)") {
          await session.refreshToken()
        }
        .onChange(of: phase) { _, v in if v != .active { workspace.persist() } }
        .onChange(of: workspace.scope) { _, _ in
          workspace.issues = []
          workspace.hasMore = false
          if workspace.scope == .assigned { workspace.created = nil }
          workspace.loading = true
        }
        .onChange(of: detail?.revoked) { _, v in
          if v == true {
            detail = nil
            mine = false
          }
        }
        .task(id: "\(mine)-\(workspace.scope.id)-\(phase)-\(detail != nil)-\(workspace.changes)") {
          guard phase == .active, detail == nil else { return }
          repeat {
            await workspace.refresh(mine)
            try? await Task.sleep(for: .seconds(mine ? 10 : 20))
          } while !Task.isCancelled
        }
    }
  }
  func show(_ id: String, reply: String? = nil) { detail = Discussion(workspace, id, reply: reply) }
  var inbox: some View {
    ForEach(items) { item in
      Button {
        if let id = item.issueId {
          show(id, reply: item.details?.commentId)
        } else {
          notification = item
        }
        Task { await workspace.mark(item) }
      } label: {
        let actor = workspace.actor(item.actorId, item.actorType)
        HStack(alignment: .top, spacing: 12) {
          Avatar(actor: actor, size: 40).overlay(alignment: .topTrailing) {
            if item.read != true {
              Circle().fill(.tint).frame(width: 10, height: 10).overlay(
                Circle().stroke(Color(uiColor: .systemBackground), lineWidth: 2))
            }
          }
          VStack(alignment: .leading, spacing: 4) {
            HStack(alignment: .firstTextBaseline) {
              Text(item.subject).font(.headline).fontWeight(item.read == true ? .medium : .semibold)
                .lineLimit(2)
              Spacer()
              if let date = item.createdAt.timestamp {
                Text(date.formatted(.relative(presentation: .numeric, unitsStyle: .narrow))).font(
                  .caption
                ).foregroundStyle(.secondary)
              }
            }
            if let actor {
              Text(actor.name + " " + item.label).font(.subheadline).foregroundStyle(.secondary)
            }
            if let body = item.body?.nonempty {
              Text(body.cleaned).font(.subheadline).lineLimit(2).foregroundStyle(.secondary)
            }
          }
        }.padding(.vertical, 9).contentShape(Rectangle())
      }.buttonStyle(.plain).accessibilityIdentifier("note-" + item.id)
    }
  }
  var issues: some View {
    Group {
      ForEach(workspace.issues) { issue in
        Button {
          show(issue.id)
        } label: {
          let owner = workspace.actor(issue.assigneeId, issue.assigneeType)
          let runs = workspace.activeRuns.filter { $0.issueId == issue.id }
          HStack(spacing: 12) {
            StatusIcon(issue: issue)
            VStack(alignment: .leading, spacing: 5) {
              Text(issue.title).font(.headline).lineLimit(2)
              Text(
                [issue.identifier, owner?.name, summary(issue, runs)].compactMap { $0 }.joined(
                  separator: " · ")
              ).font(.footnote).foregroundStyle(.secondary)
            }
            Spacer()
            if let owner { Avatar(actor: owner, size: 28) }
          }.padding(.vertical, 7).contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityIdentifier("issue-" + issue.id)
      }
      if workspace.hasMore {
        Button(tr("Show more", "加载更多")) {
          Task {
            do { try await workspace.tasks(more: true) } catch {
              workspace.problem = error.feedback
            }
          }
        }
      }
    }
  }
  func summary(_ issue: Issue, _ runs: [Run]) -> String {
    guard let run = runs.first else { return issue.label }
    if runs.count > 1 { return tr("\(runs.count) active runs", "\(runs.count) 个活动运行") }
    if run.agentId != issue.assigneeId, let actor = workspace.actor(run.agentId, "agent") {
      return actor.name + " " + run.label
    }
    return run.label
  }
  var dock: some View {
    HStack {
      HStack(spacing: 0) {
        ForEach([false, true], id: \.self) { tab in
          Button {
            mine = tab
          } label: {
            VStack(spacing: 3) {
              Image(systemName: tab ? "checklist" : "tray.fill").font(.title3)
              Text(tab ? tr("My issues", "我的任务") : tr("Inbox", "收件箱")).font(.caption2.bold())
            }.frame(maxWidth: .infinity, minHeight: 50)
              .background(mine == tab ? Color.secondary.opacity(0.12) : .clear, in: Capsule())
          }.foregroundStyle(mine == tab ? Color.accentColor : Color.primary)
            .accessibilityIdentifier(tab ? "mine" : "inbox")
            .accessibilityAddTraits(mine == tab ? .isSelected : [])
        }
      }.padding(5).background(.regularMaterial, in: Capsule()).frame(maxWidth: 280)
      Spacer(minLength: 20)
      Button {
        compose = true
      } label: {
        Image(systemName: "plus").font(.title2.weight(.medium)).frame(width: 56, height: 56)
          .background(.tint, in: Circle()).foregroundStyle(.white)
      }
      .accessibilityLabel(tr("New issue", "新建任务")).accessibilityIdentifier("new")
    }.padding(.horizontal, 22).padding(.vertical, 6).frame(maxWidth: 450)
  }
}

struct StatusIcon: View {
  let issue: Issue
  var body: some View {
    Image(
      systemName: issue.status == "done"
        ? "checkmark.circle.fill"
        : issue.status == "in_progress" ? "circle.lefthalf.filled" : "circle"
    )
    .foregroundStyle(
      issue.status == "done" ? .blue : issue.status == "in_progress" ? .orange : .secondary
    ).accessibilityLabel(issue.label)
  }
}

struct CreateIssue: View {
  let workspace: Workspace
  let finished: () -> Void
  @Environment(\.dismiss) private var dismiss
  @FocusState private var focus: Bool
  @State private var picker = false
  @State private var checked = false
  var draft: Draft { workspace.draft("create") }
  var body: some View {
    NavigationStack {
      ScrollView {
        VStack(alignment: .leading, spacing: 20) {
          TextField(
            tr("Issue title", "任务标题"),
            text: Binding(
              get: { draft.text },
              set: { s in
                var d = draft
                d.text = s
                workspace.set("create", d)
              }), axis: .vertical
          )
          .font(.title2.weight(.medium)).lineLimit(3...7).focused($focus).disabled(draft.locked)
          .accessibilityIdentifier("title")
          if let error = workspace.createError { Text(error).foregroundStyle(.red).font(.footnote) }
          if draft.locked && !workspace.createBusy {
            Text(tr("Check your recent issues before creating another.", "结果待确认，请先核对最近创建的任务。"))
            Button(tr("Check recent issues", "核对最近任务")) {
              Task {
                workspace.scope = .created
                do {
                  try await workspace.tasks()
                  checked = true
                } catch { workspace.createError = error.feedback }
              }
            }
            if checked {
              ForEach(workspace.issues.prefix(5)) { issue in
                Text(issue.identifier + " · " + issue.title).font(.footnote)
              }
              Button(tr("Already created · clear draft", "已创建，清除草稿")) {
                workspace.set("create", Draft(), save: true)
                dismiss()
                finished()
              }
              Button(tr("Not found · keep editing", "未创建，继续编辑")) {
                var d = draft
                d.pending = nil
                workspace.set("create", d, save: true)
              }
            }
          }
          HStack {
            Button {
              picker = true
            } label: {
              if let owner = draft.owner {
                Avatar(actor: owner, size: 24)
                Text(owner.name).lineLimit(1)
              } else {
                Label(tr("Unassigned", "未指派"), systemImage: "person")
              }
              Image(systemName: "chevron.down").font(.caption)
            }.foregroundStyle(.primary).disabled(draft.locked).accessibilityIdentifier("assignee")
            Spacer()
            Button(draft.owner == nil ? tr("Create", "创建") : tr("Create & assign", "创建并指派")) {
              Task {
                if await workspace.create() {
                  finished()
                  dismiss()
                }
              }
            }.buttonStyle(.borderedProminent).buttonBorderShape(.capsule).disabled(
              draft.text.clean.isEmpty || draft.locked || workspace.createBusy
            ).accessibilityIdentifier("create")
          }
        }.padding(22)
      }.navigationTitle(tr("New issue", "新建任务")).navigationBarTitleDisplayMode(.inline)
        .toolbar {
          ToolbarItem(placement: .cancellationAction) {
            Button(tr("Close", "关闭"), systemImage: "xmark") { dismiss() }.disabled(
              workspace.createBusy)
          }
        }
        .interactiveDismissDisabled(workspace.createBusy)
        .onAppear { focus = true }.onDisappear { workspace.persist() }
        .sheet(isPresented: $picker) {
          PickerList(workspace: workspace, selecting: true, picked: draft.owner) { entry in
            var d = draft
            d.owner = entry
            workspace.set("create", d)
          }
        }
    }
  }
}
