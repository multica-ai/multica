import SwiftUI

@MainActor @Observable final class Session {
  var user: Person?
  var spaces = [Space]()
  var selected: Workspace?
  var loading = true
  var problem: String?
  private var token: String?
  private var nextCheck = Date.distantPast
  private var refreshing = false
  private var storageKey: String { Client.server.absoluteString }
  var api: Client {
    Client(
      token: token,
      unauthorized: { [weak self] old in
        if self?.token == old { self?.logout() }
      })
  }
  func restore() async {
    defer { loading = false }
    #if DEBUG && targetEnvironment(simulator)
      if ProcessInfo.processInfo.environment["MULTICA_TEST_RESET"] == "1" {
        logout()
        return
      }
    #endif
    if let data = Keychain.load(storageKey), let saved = String(data: data, encoding: .utf8) {
      token = saved
      await loadSpaces()
      await refreshToken()
    }
  }
  func login(_ email: String, _ code: String) async throws {
    let login: Login = try await Client().post("/auth/verify-code", ["email": email, "code": code])
    guard !login.token.isEmpty, Keychain.put(storageKey, Data(login.token.utf8)) else {
      throw Failure(status: 0)
    }
    token = login.token
    user = login.user
    await loadSpaces()
  }
  func loadSpaces() async {
    problem = nil
    let client = api
    do {
      let me: Person = try await client.read("/api/me")
      let list: [Space] = try await client.read("/api/workspaces")
      guard client.token == token else { return }
      user = me
      spaces = list
      if list.count == 1, let space = list.first { select(space) }
    } catch { if token != nil { problem = error.feedback } }
  }
  func refreshToken() async {
    guard let current = token, !refreshing, Date() >= nextCheck else { return }
    refreshing = true
    defer { refreshing = false }
    do {
      let check: Renewal = try await api.post("/api/auth/refresh")
      guard token == current else { return }
      if let renewed = check.token?.nonempty {
        guard Keychain.put(storageKey, Data(renewed.utf8)) else { return }
        token = renewed
        selected?.api = apiFor(selected?.space.id)
      }
      nextCheck = Date().addingTimeInterval(Double(max(5, check.checkAgainInSeconds ?? 5)))
    } catch { if token == current { nextCheck = Date().addingTimeInterval(5) } }
  }
  private func apiFor(_ space: String?) -> Client {
    var client = api
    client.workspace = space
    return client
  }
  func select(_ space: Space) {
    guard let user, space.id != selected?.space.id else { return }
    selected?.persist()
    selected?.valid = false
    selected = Workspace(api: apiFor(space.id), space: space, user: user)
  }
  func logout() {
    selected?.valid = false
    selected = nil
    Keychain.put(storageKey, nil)
    Keychain.put(storageKey + "/drafts", nil)
    token = nil
    user = nil
    spaces = []
    problem = nil
    loading = false
    nextCheck = .distantPast
  }
}

enum Scope: String, CaseIterable, Identifiable {
  case created = "created_by_user_id"
  case assigned = "assignee_id"
  var id: String { rawValue }
  var label: String {
    self == .created ? tr("Created by me", "我创建的") : tr("Assigned to me", "我负责的")
  }
}

@MainActor @Observable final class Workspace {
  var api: Client
  let space: Space
  let user: Person
  var valid = true
  var notifications = [NotificationItem]()
  var unread = 0
  var people = [Actor]()
  var choices = [Actor]()
  var issues = [Issue]()
  var activeRuns = [Run]()
  var scope = Scope.created
  var hasMore = false
  var problem: String?
  var loading = true
  var created: Issue?
  var createBusy = false
  var createError: String?
  var changes = 0
  private var feedVersion = 0
  private var taskVersion = 0
  private var drafts = [String: Draft]()
  private var draftStore: String { Client.server.absoluteString + "/drafts" }
  private var prefix: String { user.id + "/" + space.id + "/" }
  init(api: Client, space: Space, user: Person) {
    self.api = api
    self.space = space
    self.user = user
    if let data = Keychain.load(draftStore),
      let saved = try? JSONDecoder().decode([String: Draft].self, from: data)
    {
      drafts = saved.filter { $0.key.hasPrefix(prefix) }
    }
  }
  func draft(_ target: String) -> Draft { drafts[prefix + target] ?? Draft() }
  @discardableResult func set(_ target: String, _ draft: Draft, save: Bool = false) -> Bool {
    guard valid else { return false }
    drafts[prefix + target] = draft
    return !save || persist()
  }
  @discardableResult func persist() -> Bool {
    guard valid else { return false }
    var saved =
      Keychain.load(draftStore).flatMap {
        try? JSONDecoder().decode([String: Draft].self, from: $0)
      } ?? [:]
    saved = saved.filter { !$0.key.hasPrefix(prefix) }
    for (key, draft) in drafts
    where draft.locked || !draft.text.isEmpty || draft.owner != nil
      || draft.mentions?.isEmpty == false
    {
      saved[key] = draft
    }
    guard let data = try? JSONEncoder().encode(saved) else { return false }
    return Keychain.put(draftStore, data)
  }
  func revoke(_ id: String) {
    taskVersion += 1
    feedVersion += 1
    drafts = drafts.filter { !$0.key.hasPrefix(prefix + id + "/") }
    issues.removeAll { $0.id == id }
    notifications.removeAll { $0.issueId == id }
    activeRuns.removeAll { $0.issueId == id }
    if created?.id == id { created = nil }
    persist()
  }
  func actor(_ id: String?, _ type: String?) -> Actor? {
    guard let id, let type else { return nil }
    if let person = people.first(where: { $0.key == id && $0.type == type }) { return person }
    let name =
      type == "agent"
      ? tr("Agent", "智能体") : type == "squad" ? tr("Squad", "小队") : tr("Member", "成员")
    return Actor(key: id, type: type, name: name)
  }
  func directory() async throws {
    async let users: [Person] = api.read("/api/workspaces/\(space.id)/members")
    async let agents: [Person] = api.read("/api/agents")
    async let squads: [Person] = api.read("/api/squads")
    let (members, bots, teams) = try await (users, agents, squads)
    let guest = space.role == "guest" || members.first { $0.userId == user.id }?.role == "guest"
    let allowed = Set(
      bots.filter { bot in
        !guest && bot.archivedAt == nil
          && (bot.ownerId == user.id
            || (bot.permissionMode == "public_to"
              && bot.invocationTargets?.contains(where: {
                $0.targetType == "workspace"
                  || ($0.targetType == "member" && $0.targetId == user.id)
              }) == true))
      }.map(\.id))
    let groups = Set(
      teams.filter { $0.archivedAt == nil && allowed.contains($0.leaderId ?? "") }.map(\.id))
    people = bots.map { Actor(key: $0.id, type: "agent", name: $0.display, icon: $0.avatarUrl) }
    people += teams.map { Actor(key: $0.id, type: "squad", name: $0.display, icon: $0.avatarUrl) }
    people += members.compactMap { member in
      member.userId.map {
        Actor(key: $0, type: "member", name: member.display, icon: member.avatarUrl)
      }
    }
    choices = people.filter {
      switch $0.type {
      case "agent": return allowed.contains($0.key)
      case "squad": return groups.contains($0.key)
      default: return true
      }
    }
  }
  func feed() async throws {
    feedVersion += 1
    let v = feedVersion
    async let items: [NotificationItem] = api.read("/api/inbox")
    async let summary: Count = api.read("/api/inbox/unread-count")
    let (list, n) = try await (items, summary)
    guard valid, v == feedVersion else { return }
    notifications = NotificationItem.grouped(
      list.filter { $0.workspaceId == space.id && $0.archived != true })
    unread = n.count
  }
  func mark(_ note: NotificationItem) async {
    guard note.read != true else { return }
    do {
      try await api.write("/api/inbox/\(note.id)/read")
      try await feed()
    } catch { problem = error.feedback }
  }
  func tasks(more: Bool = false) async throws {
    let selected = scope
    taskVersion += 1
    let v = taskVersion
    let offset = more ? issues.count : 0
    let limit = more ? 40 : min(100, max(40, issues.count))
    async let page: IssuePage = api.read(
      "/api/issues", [selected.rawValue: user.id, "offset": String(offset), "limit": String(limit)])
    async let snapshot: [Run] = api.read("/api/agent-task-snapshot")
    let (value, runs) = try await (page, snapshot)
    if selected == .created && value.createdByUserId != user.id { throw Failure(status: 400) }
    var fetched = value.issues
    // Refresh the loaded pages together so polling never drops the current row.
    while !more && !fetched.isEmpty && fetched.count < min(issues.count, value.total) {
      guard valid, v == taskVersion, scope == selected else { return }
      let next: IssuePage = try await api.read(
        "/api/issues",
        [
          selected.rawValue: user.id, "offset": String(fetched.count), "limit": String(limit),
        ])
      if selected == .created && next.createdByUserId != user.id { throw Failure(status: 400) }
      if next.issues.isEmpty { break }
      fetched += next.issues
    }
    guard valid, v == taskVersion, scope == selected else { return }
    let rows = fetched.filter {
      $0.workspaceId == space.id
        && (selected == .created || ($0.assigneeType == "member" && $0.assigneeId == user.id))
    }
    var ids = Set<String>()
    issues = ((more ? issues : []) + rows).filter { ids.insert($0.id).inserted }
    hasMore = offset + fetched.count < value.total && !fetched.isEmpty
    activeRuns = runs.filter {
      $0.active && $0.kind != "quick_create" && $0.restricted != true
        && ($0.workspaceId == nil || $0.workspaceId == space.id)
    }
  }
  func refresh(_ mine: Bool, includePeople: Bool = false) async {
    guard valid else { return }
    defer { loading = false }
    do {
      if mine { try await tasks() } else { try await feed() }
      if includePeople || people.isEmpty { try await directory() }
      problem = nil
    } catch  where Task.isCancelled {} catch { problem = error.feedback }
  }
  func create() async -> Bool {
    let draft = draft("create")
    guard !draft.text.clean.isEmpty, !draft.locked, !createBusy else { return false }
    createBusy = true
    createError = nil
    defer { createBusy = false }
    var body = ["title": draft.text.clean, "status": "todo"]
    if let owner = draft.owner {
      body["assignee_type"] = owner.type
      body["assignee_id"] = owner.key
    }
    var pending = draft
    pending.pending = "create"
    guard set("create", pending, save: true) else { return false }
    do {
      let issue: Issue = try await api.post("/api/issues", body)
      guard issue.workspaceId == space.id, valid else { throw Failure(status: 0) }
      set("create", Draft(), save: true)
      scope = .created
      created = issue
      issues.removeAll()
      changes += 1
      return true
    } catch {
      if !error.unclear { set("create", draft, save: true) }
      createError = error.feedback
      return false
    }
  }
}
