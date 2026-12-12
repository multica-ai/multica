import SwiftUI

@MainActor @Observable final class Discussion {
  let workspace: Workspace
  let id: String
  var api: Client { workspace.api }
  var base: String { "/api/issues/" + id }
  var issue: Issue?
  var comments = [Comment]()
  var runs = [Run]()
  var steps = [Step]()
  private var messages = [Message]()
  var reply: String?
  var selected: String?
  var history = false
  var revoked = false
  var error: String?
  var offline = false
  var busy = false
  var cursor: Cursor?
  var noAccess = Set<String>()
  var cannotAdd = Set<String>()
  var cannotRepeat = Set<String>()
  var cannotCancel = Set<String>()
  var scrollTo: String?
  private var first = true
  private var version = 0
  private var loadedOlder = false
  // Only an explicit check in this run view can authorize a local unlock.
  private var checkedControl: (task: String, action: String)?
  init(_ workspace: Workspace, _ id: String, reply: String? = nil) {
    self.workspace = workspace
    self.id = id
    self.reply = reply
  }
  var current: Run? { runs.first { $0.id == selected } }
  var live: [Run] { runs.filter { $0.active } }
  var parent: Comment? { comments.first { $0.id == reply && $0.deletedAt == nil } }
  var canPostComment: Bool { reply == nil || parent != nil }
  var retryComment: Bool { draft.pending == "retry" && canPostComment }
  var target: String { id + "/comment/" + (reply ?? "root") }
  func runKey(_ task: String) -> String { id + "/run/" + task }
  var draft: Draft { workspace.draft(target) }
  func draft(_ task: String) -> Draft { workspace.draft(runKey(task)) }
  func others(_ run: Run) -> [Run] {
    runs.filter {
      $0.id != run.id && $0.agentId == run.agentId && ($0.active || draft($0.id).pending == "again")
    }
  }
  func available(_ run: Run) -> Bool { run.restricted != true && !noAccess.contains(run.id) }
  func open(_ task: String?) {
    version += 1
    checkedControl = nil
    steps = []
    messages = []
    error = nil
    selected = task
  }
  private func purge() {
    version += 1
    workspace.revoke(id)
    issue = nil
    comments = []
    runs = []
    steps = []
    messages = []
    selected = nil
    reply = nil
    revoked = true
  }
  private func restrict(_ task: String) {
    guard noAccess.insert(task).inserted else { return }
    workspace.set(runKey(task), Draft(), save: true)
    if selected == task {
      steps = []
      messages = []
    }
  }
  private func upsert(_ values: [Comment]) {
    var ids = Set<String>()
    comments = (values + comments).filter { $0.issueId == id && ids.insert($0.id).inserted }.sorted
    { $0.createdAt < $1.createdAt }
  }
  func threadPage(_ cursor: Cursor? = nil) async throws -> Page<[Comment]> {
    var query = ["recent": "20"]
    if let cursor {
      query["before"] = cursor.before
      query["before_id"] = cursor.id
    }
    return try await api.page(base + "/comments", query)
  }
  func more() async {
    guard !busy, let cursor else { return }
    busy = true
    version += 1
    defer { busy = false }
    do {
      let page = try await threadPage(cursor)
      upsert(page.value)
      loadedOlder = true
      self.cursor = page.next == cursor ? nil : page.next
    } catch { self.error = error.feedback }
  }
  private func access() async throws -> Issue {
    do {
      let row: Issue = try await api.read(base)
      guard row.id == id, row.workspaceId == workspace.space.id else { throw Failure(status: 404) }
      return row
    } catch {
      if (error as? Failure)?.denied == true { purge() }
      throw error
    }
  }
  private func runList() async throws -> [Run] {
    let list: [Run] = try await api.read(base + "/task-runs")
    return Run.visible(list, issue: id, space: workspace.space.id)
  }
  private func apply(_ list: [Run]) {
    runs = list
    for run in runs where run.restricted == true { restrict(run.id) }
    if let selected, current == nil { restrict(selected) }
    if current?.transcriptPurgedAt != nil {
      steps = []
      messages = []
    }

  }
  func refresh() async {
    guard !busy, !revoked, workspace.valid else { return }
    version += 1
    let ticket = version
    do {
      let row = try await access()
      guard ticket == version else { return }
      issue = row
      async let recent = threadPage()
      async let tasks = runList()
      let (page, list) = try await (recent, tasks)
      guard ticket == version, !revoked else { return }
      apply(list)
      if !loadedOlder { cursor = page.next }
      if page.next == nil && !loadedOlder { comments = [] }
      upsert(page.value)
      if first, let reply, parent == nil {
        do {
          let thread: [Comment] = try await api.read(base + "/comments", ["thread": reply])
          guard ticket == version else { return }
          upsert(thread)
        } catch let e as Failure where e.status == 404 {}
        if parent == nil && !draft.locked { self.reply = nil }
      }
      if first {
        scrollTo = reply ?? (comments.count > 4 ? "end" : "start")
        first = false
      }
      if let run = current, available(run), run.transcriptPurgedAt == nil {
        do {
          let last = messages.map(\.seq).max()
          let query = last.map { ["since": String($0)] } ?? [:]
          let delta: [Message] = try await api.read("/api/tasks/\(run.id)/messages", query)
          guard ticket == version, selected == run.id else { return }
          let incoming = delta.filter { $0.taskId == run.id && $0.seq > (last ?? -1) }
          if !incoming.isEmpty {
            messages += incoming
            steps = Step.timeline(messages, task: run.id)
          }
        } catch let e as Failure where e.denied {
          guard ticket == version else { return }
          restrict(run.id)
          _ = try await access()
        }
      }
      if ticket == version { offline = false }
    } catch  where Task.isCancelled {} catch {
      guard ticket == version else { return }
      checkedControl = nil
      if (error as? Failure)?.denied == true {
        do { _ = try await access() } catch { return }
      }
      offline = true
    }
  }

  private func begin() -> Bool {
    guard workspace.valid, !revoked, !busy, !offline else { return false }
    version += 1
    checkedControl = nil
    busy = true
    error = nil
    return true
  }
  private func save(_ draft: Draft, at key: String) -> Bool {
    guard workspace.set(key, draft, save: true) else {
      self.error = tr("Couldn’t save draft. Nothing was sent.", "草稿保存失败，尚未发送。")
      return false
    }
    return true
  }
  func sendComment() async {
    var data = draft
    let checking = data.request != nil && !retryComment
    guard !data.text.clean.isEmpty, canPostComment || checking, begin() else {
      return
    }
    defer { busy = false }
    data.pending = nil
    let key = data.request ?? UUID().uuidString
    data.request = key
    guard save(data, at: target) else { return }
    var query = [String: String]()
    query["parent_id"] = reply
    do {
      let sent: Comment
      if checking {
        sent = try await api.read(base + "/comments/idempotent", query, key: key)
      } else {
        query["content"] = data.commentBody
        sent = try await api.post(base + "/comments", query, key: key)
      }
      guard sent.issueId == id, sent.parentId == reply else { throw Failure(status: 0) }
      upsert([sent])
      scrollTo = sent.id
      workspace.set(target, Draft(), save: true)
      workspace.changes += 1
    } catch {
      if checking, (error as? Failure)?.status == 404 {
        do { _ = try await access() } catch { return }
        if !canPostComment {
          self.error = tr("No receipt yet. The original comment was removed.", "暂无回执，原评论已删除。")
        } else {
          data.pending = "retry"
          self.error = tr("No receipt yet. Retry with the original key.", "暂无回执，可用原请求重试。")
        }
      } else if !checking && !error.unclear && (error as? Failure)?.status != 409 {
        data.request = nil
        self.error = error.feedback
        if (error as? Failure)?.denied == true { _ = try? await access() }
      } else {
        self.error = tr("Check whether the comment arrived.", "请核对评论是否已发送。")
      }
      if !revoked { workspace.set(target, data, save: true) }
    }
  }

  func carry(_ task: String) {
    let data = draft(task)
    guard !data.locked, !data.text.clean.isEmpty, !busy else { return }
    reply = nil
    var top = draft
    guard !top.locked else {
      error = tr("Check the existing comment first.", "请先核对新讨论的回执。")
      return
    }
    top.text = [top.text, data.text].filter { !$0.isEmpty }.joined(separator: "\n")
    workspace.set(target, top)
    workspace.set(runKey(task), Draft(), save: true)
    open(nil)
    history = false
    scrollTo = "end"
  }

  func supplement(_ run: Run, retry: Comment? = nil) async {
    let key = runKey(run.id)
    var data = draft(run.id)
    guard selected == run.id, available(run), data.pending == nil else { return }
    if let retry {
      guard !data.locked, retry.authorType == "member", retry.authorId == workspace.user.id,
        retry.receipt(run.id)?.mayRetry(run) == true
      else { return }
      data.pending = retry.id
    } else {
      guard !data.text.clean.isEmpty,
        data.request != nil || (run.canAdd && !cannotAdd.contains(run.id))
      else { return }
      data.request = data.request ?? UUID().uuidString
    }
    guard begin() else { return }
    defer { busy = false }
    guard save(data, at: key) else { return }
    let url = base + "/tasks/\(run.id)/supplements"
    do {
      if let retry {
        try await api.write(url + "/\(retry.id)/retry")
        data.pending = nil
      } else if let uuid = data.request {
        let sent: Comment = try await api.post(
          url, ["client_request_id": uuid, "content": data.text.clean])
        guard sent.issueId == id else { throw Failure(status: 0) }
        upsert([sent])
        data = Draft()
      }
      workspace.set(key, data, save: true)
      workspace.changes += 1
      busy = false
      await refresh()
    } catch {
      if let failure = error as? Failure, !failure.ambiguous {
        data.request = nil
        data.pending = nil
        workspace.set(key, data, save: true)
        switch failure.code {
        case "task_supplement_turn_ended", "task_supplement_unsupported":
          cannotAdd.insert(run.id)
          self.error = tr("This run can no longer receive messages.", "本轮已无法接收追加消息。")
        case "task_supplement_not_retryable":
          self.error = tr("This message cannot be retried.", "此消息已不可重试。")
        default: self.error = failure.localizedDescription
        }
        busy = false
        await refresh()
      } else {
        self.error = tr("Delivery unconfirmed.", "送达结果待核对。")
      }
    }
  }

  private func clearPending(_ task: String) {
    let original = draft(task)
    var data = original
    data.pending = nil
    data.priorRuns = nil
    if !workspace.set(runKey(task), data, save: true) {
      workspace.set(runKey(task), original)
      error = tr("Couldn’t save the result. Refresh again.", "无法保存核对结果，请重新刷新。")
    }
  }

  func control(_ run: Run, again: Bool) async {
    var data = draft(run.id)
    guard selected == run.id, available(run), !data.locked,
      again
        ? (run.repeatable && others(run).isEmpty && !cannotRepeat.contains(run.id))
        : (run.active && !cannotCancel.contains(run.id)),
      begin()
    else { return }
    defer { busy = false }
    let key = runKey(run.id)
    if again {
      do {
        let list = try await runList()
        apply(list)
        guard let current, current.id == run.id, available(current), current.repeatable,
          others(current).isEmpty
        else {
          return
        }
        data.priorRuns = list.map(\.id)
      } catch {
        self.error = error.feedback
        _ = try? await access()
        return
      }
    }
    data.pending = again ? "again" : "cancel"
    guard save(data, at: key) else { return }
    do {
      if again {
        let result: Run = try await api.post(base + "/rerun", ["task_id": run.id])
        guard result.issueId == id, result.id != run.id, result.agentId == run.agentId else {
          throw Failure(status: 0)
        }
        runs.insert(result, at: 0)
        open(result.id)
      } else {
        try await api.write("/api/tasks/\(run.id)/cancel")
      }
      clearPending(run.id)
      workspace.changes += 1
      busy = false
      await refresh()
    } catch {
      if let failure = error as? Failure, !failure.ambiguous {
        clearPending(run.id)
        if again && (failure.status == 400 || failure.status == 403) {
          cannotRepeat.insert(run.id)
          self.error =
            failure.status == 403
            ? tr("You can’t invoke this agent.", "没有调用该智能体的权限。")
            : tr("This source can’t be rerun. Triage runs are excluded.", "此来源不支持重跑，分诊运行无法重跑。")
        } else if failure.status == 403 {
          cannotCancel.insert(run.id)
          self.error = tr("You can’t stop this run.", "没有停止本轮的权限。")
        } else {
          self.error = error.feedback
        }
        busy = false
        await refresh()
      }
    }
  }

  private func matchingRerun(_ run: Run, _ data: Draft) -> Run? {
    runs.first {
      $0.attribution?.rerunOfTaskId == run.id && $0.agentId == run.agentId
        && !(data.priorRuns ?? []).contains($0.id)
    }
  }

  func canUnlock(_ run: Run) -> Bool {
    guard let checkedControl, checkedControl.task == run.id, let source = current,
      source.id == run.id, available(source), workspace.valid, !revoked
    else { return false }
    let data = draft(run.id)
    guard data.pending == checkedControl.action else { return false }
    // A later poll may already have confirmed the action.
    switch checkedControl.action {
    case "cancel": return source.active
    case "again": return source.repeatable && matchingRerun(source, data) == nil
    default: return false
    }
  }

  func unlock(_ run: Run) {
    guard canUnlock(run), begin() else { return }
    clearPending(run.id)
    busy = false
  }

  // Cancel and rerun have no idempotency key. Never replay them here.
  func reconcile(_ run: Run) async {
    let data = draft(run.id)
    guard selected == run.id, available(run), let pending = data.pending, begin() else { return }
    defer { busy = false }
    do {
      let list = try await runList()
      guard selected == run.id, workspace.valid, !revoked else { return }
      apply(list)
      guard let source = current, available(source) else { return }
      if pending == "again" {
        guard let new = matchingRerun(source, data) else {
          checkedControl = (run.id, pending)
          return
        }
        open(new.id)
      } else if pending == "cancel" {
        guard !source.active else {
          checkedControl = (run.id, pending)
          return
        }
      } else {
        let thread: [Comment] = try await api.read(base + "/comments", ["thread": pending])
        upsert(thread)
        guard thread.first(where: { $0.id == pending })?.receipt(run.id) != nil else { return }
      }
      clearPending(run.id)
    } catch {
      self.error = error.feedback
      _ = try? await access()
    }
  }
}
