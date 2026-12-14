import Foundation

func tr(_ english: String, _ chinese: String) -> String {
  Locale.preferredLanguages.first?.hasPrefix("zh") == true ? chinese : english
}

extension String {
  var clean: String { trimmingCharacters(in: .whitespacesAndNewlines) }
  var nonempty: String? { clean.isEmpty ? nil : self }
  var timestamp: Date? {
    (try? Date(self, strategy: .iso8601.time(includingFractionalSeconds: true)))
      ?? (try? Date(self, strategy: .iso8601))
  }
}

struct Draft: Codable {
  var text = ""
  var request: String?
  var priorRuns: [String]?
  var mentions: [Actor]?
  var commentBody: String {
    ((mentions ?? []).map(\.mention) + [text.clean]).joined(separator: " ")
  }
  var owner: Actor?
  var pending: String?
  var locked: Bool { request != nil || pending != nil }
}

struct Login: Decodable {
  let token: String
  let user: Person
}
struct Renewal: Decodable {
  let token: String?
  let checkAgainInSeconds: Int?
}
struct Space: Decodable, Identifiable {
  let id, name: String
  let slug, role: String?
}
struct Count: Decodable { let count: Int }
struct Person: Decodable, Identifiable {
  let id: String
  let name, email, userId, avatarUrl, archivedAt, ownerId, permissionMode, role, leaderId: String?
  let invocationTargets: [Grant]?
  struct Grant: Decodable { let targetType, targetId: String? }
  var display: String { name?.nonempty ?? email ?? tr("Member", "成员") }
}

struct Actor: Hashable, Identifiable, Codable {
  let key, type, name: String
  var icon: String?
  var id: String { type + ":" + key }
  var glyph: String {
    switch type {
    case "agent": return "sparkle"
    case "squad": return "square.stack.3d.up"
    default: return "person"
    }
  }
  var mention: String {
    let label = name.replacingOccurrences(
      of: #"[\\\[\]\r\n]"#, with: "", options: .regularExpression)
    return "[@\(label)](mention://\(type)/\(key))"
  }
}

struct NotificationItem: Decodable, Identifiable {
  let id, title, createdAt: String
  let body, issueId, issueTitle, issueIdentifier, actorId, actorType, type, workspaceId: String?
  var read: Bool?
  let archived: Bool?
  var details: Details?
  struct Details: Decodable { let commentId: String? }
  var subject: String { issueTitle?.nonempty ?? title }
  var label: String {
    switch type {
    case "issue_assigned", "assignment": return tr("assigned you an issue", "指派给你")
    case "mention", "mentioned", "comment_mention": return tr("mentioned you", "提及了你")
    case "comment_reply", "reply": return tr("replied to you", "回复了你")
    default:
      return details?.commentId == nil ? tr("updated an issue", "更新了任务") : tr("commented", "发表了评论")
    }
  }
  static func grouped(_ items: [Self]) -> [Self] {
    let groups = Dictionary(grouping: items.filter { $0.archived != true }) { $0.issueId ?? $0.id }
    return groups.values.compactMap { group -> Self? in
      let ordered = group.sorted { $0.createdAt > $1.createdAt }
      guard var latest = ordered.first else { return nil }
      let unread = ordered.filter { $0.read != true }
      latest.read = unread.isEmpty
      // Match the web inbox: show the newest item but land on the oldest
      // unread discussion, preferring comments over reactions.
      if unread.isEmpty {
        latest.details = ordered.first { $0.details?.commentId != nil }?.details
      } else {
        let target =
          unread.last { $0.type != "reaction_added" && $0.details?.commentId != nil }
          ?? unread.last { $0.details?.commentId != nil }
        latest.details = target?.details
      }
      return latest
    }.sorted { $0.createdAt > $1.createdAt }
  }
}
struct IssuePage: Decodable {
  let issues: [Issue]
  let total: Int
  let createdByUserId: String?
}
struct Issue: Decodable, Identifiable {
  let id, title, identifier, status: String
  let description, assigneeType, assigneeId, statusName, workspaceId, updatedAt, createdAt: String?
  let attachments: [Attachment]?
  var label: String {
    if let name = statusName?.nonempty { return name }
    switch status {
    case "todo": return tr("Todo", "待办")
    case "backlog": return tr("Backlog", "待规划")
    case "in_progress": return tr("In progress", "进行中")
    case "in_review": return tr("In review", "审核中")
    case "done": return tr("Done", "已完成")
    case "cancelled": return tr("Canceled", "已取消")
    case "blocked": return tr("Blocked", "受阻")
    default: return status.replacingOccurrences(of: "_", with: " ").capitalized
    }
  }
}
struct Attachment: Decodable, Identifiable {
  let id: String
  let filename, contentType: String?
  let sizeBytes: Int?
  var preview: Bool { contentType?.hasPrefix("image/") == true && (sizeBytes ?? 0) <= 12_000_000 }
}
struct Comment: Decodable, Identifiable {
  let id, issueId, authorType, authorId, content, createdAt: String
  let parentId, deletedAt, sourceTaskId: String?
  let attachments: [Attachment]?
  let supplements: [Receipt]?
  let supplementTaskId, supplementStatus, supplementFailureReason: String?
  func receipt(_ task: String) -> Receipt? {
    if let r = supplements?.first(where: { $0.taskId == task }) { return r }
    guard supplementTaskId == task, let status = supplementStatus else { return nil }
    return Receipt(taskId: task, status: status, failureReason: supplementFailureReason)
  }
}
struct Receipt: Decodable {
  let taskId, status: String
  let failureReason: String?
  var label: String {
    switch status {
    case "pending": return tr("Pending delivery", "等待投递")
    case "delivering": return tr("Waiting for agent", "等待智能体读取")
    case "delivered": return tr("Read by agent", "智能体已读取")
    case "failed":
      switch failureReason {
      case "provider_rejected": return tr("Delivery declined", "未送达 · 服务方拒绝")
      case "turn_not_started": return tr("Run hasn't started", "未送达 · 本轮尚未启动")
      case "timeout": return tr("Delivery timed out", "未送达 · 超时")
      case "turn_ended": return tr("Run ended before delivery", "运行已结束，未送达")
      default: return tr("Not delivered", "未送达")
      }
    default: return tr("Checking delivery", "正在核对")
    }
  }
  func mayRetry(_ run: Run) -> Bool {
    run.id == taskId && run.canAdd && status == "failed" && failureReason != "turn_ended"
  }
}

struct Run: Decodable, Identifiable {
  let id, agentId, status: String
  let issueId, workspaceId, kind, triggerSummary, startedAt, completedAt, createdAt,
    transcriptPurgedAt, supplementCapability: String?
  let canSupplement, restricted: Bool?
  let attribution: Attribution?
  struct Attribution: Decodable { let rerunOfTaskId: String? }
  var active: Bool {
    ["queued", "deferred", "dispatched", "waiting_local_directory", "running"].contains(status)
  }
  var canAdd: Bool {
    restricted != true && status == "running" && canSupplement == true
      && supplementCapability == "task-supplement-v1"
  }
  var repeatable: Bool {
    restricted != true && ["failed", "cancelled"].contains(status) && kind != "triage"
  }
  var label: String {
    switch status {
    case "queued": return tr("Queued", "排队中")
    case "deferred": return tr("Deferred", "等待调度")
    case "waiting_local_directory": return tr("Waiting for directory", "等待工作目录")
    case "dispatched": return tr("Starting", "正在启动")
    case "running": return tr("Running", "运行中")
    case "completed": return tr("Completed", "运行完成")
    case "failed": return tr("Failed", "运行失败")
    case "cancelled": return tr("Stopped", "已停止")
    default: return status
    }
  }
  static func visible(_ values: [Run], issue: String, space: String) -> [Run] {
    values.filter {
      $0.issueId == issue && ($0.workspaceId == nil || $0.workspaceId == space)
        && $0.kind != "quick_create"
    }
    .sorted { ($0.createdAt ?? "") > ($1.createdAt ?? "") }
  }
}
struct Message: Decodable {
  let taskId, type: String
  let seq: Int
  let content, callId, tool: String?
}
struct Step: Identifiable {
  let id: Int
  let label: String
  let detail: String?
  var complete: Bool
  static func timeline(_ messages: [Message], task: String) -> [Self] {
    var result = [Step]()
    var calls = [String: Int]()
    var seen = Set<Int>()
    for m in messages.sorted(by: { $0.seq < $1.seq })
    where m.taskId == task && seen.insert(m.seq).inserted {
      switch m.type {
      case "tool_use":
        if let call = m.callId { calls[call] = result.count }
        result.append(
          Step(id: m.seq, label: m.tool ?? tr("Tool", "工具"), detail: nil, complete: false))
      case "tool_result":
        if let call = m.callId, let i = calls.removeValue(forKey: call) {
          result[i].complete = true
        }
      case "text":
        guard let content = m.content?.clean.nonempty else { continue }
        result.append(
          Step(id: m.seq, label: tr("Agent update", "智能体进展"), detail: content, complete: true))
      case "error":
        result.append(
          Step(id: m.seq, label: tr("Step failed", "步骤未完成"), detail: nil, complete: false))
      default: continue  // Never surface raw thinking, tool arguments or output.
      }
    }
    return result
  }
}
