import XCTest

@testable import Multica

final class Contracts: XCTestCase {
  func decode<T: Decodable>(_ value: String) throws -> T {
    let d = JSONDecoder()
    d.keyDecodingStrategy = .convertFromSnakeCase
    return try d.decode(T.self, from: Data(value.utf8))
  }
  func testInboxAnchorAndMention() throws {
    let rows: [NotificationItem] = try decode(
      #"""
      [{"id":"3","issue_id":"i","title":"Latest","created_at":"03","read":true},
       {"id":"1","issue_id":"i","title":"Reaction","created_at":"01","type":"reaction_added","read":false,"details":{"comment_id":"old"}},
       {"id":"2","issue_id":"i","title":"Reply","created_at":"02","read":false,"details":{"comment_id":"target"}}]
      """#)
    let groups = NotificationItem.grouped(rows)
    XCTAssertEqual(groups.count, 1)
    XCTAssertEqual(groups.first?.title, "Latest")
    XCTAssertEqual(groups.first?.read, false)
    XCTAssertEqual(groups.first?.details?.commentId, "target")
    let person = Actor(key: "abc", type: "member", name: "Lin")
    XCTAssertEqual(
      Draft(text: "please check", mentions: [person]).commentBody,
      "[@Lin](mention://member/abc) please check")
  }
  func testRunVisibilityAndDelivery() throws {
    let run: Run = try decode(
      #"{"id":"r","issue_id":"i","workspace_id":"w","agent_id":"agent","status":"running","can_supplement":true,"supplement_capability":"task-supplement-v1"}"#
    )
    let privateRun: Run = try decode(
      #"{"id":"s","issue_id":"i","agent_id":"a","status":"running","restricted":true,"can_supplement":true,"supplement_capability":"task-supplement-v1"}"#
    )
    let quick: Run = try decode(
      #"{"id":"q","agent_id":"a","issue_id":"i","kind":"quick_create","status":"failed"}"#)
    XCTAssertTrue(run.canAdd)
    XCTAssertFalse(privateRun.canAdd)
    XCTAssertTrue(Run.visible([run], issue: "i", space: "other").isEmpty)
    XCTAssertEqual(Run.visible([run, quick], issue: "i", space: "w").map(\.id), ["r"])
    let failures = ["timeout", "turn_ended", "provider_rejected", "turn_not_started"].map {
      Receipt(taskId: "r", status: "failed", failureReason: $0)
    }
    XCTAssertEqual(Set(failures.map(\.label)).count, 4)
    XCTAssertFalse(failures[1].mayRetry(run))
    XCTAssertTrue(failures[0].mayRetry(run))
    XCTAssertFalse(failures[0].mayRetry(privateRun))
  }
  func testMessagesArePairedOnlyInsideOneRun() throws {
    let messages: [Message] = try decode(
      #"""
      [{"task_id":"r","seq":3,"call_id":"x","type":"tool_result","output":"secret"},
      {"task_id":"r","seq":1,"call_id":"x","type":"tool_use","tool":"Read"},
      {"task_id":"r","seq":1,"type":"text","content":"duplicate"},
      {"task_id":"r","seq":2,"type":"thinking","content":"secret"},
      {"task_id":"b","seq":4,"type":"text","content":"other"}]
      """#)
    let steps = Step.timeline(messages, task: "r")
    XCTAssertEqual(steps.count, 1)
    XCTAssertEqual(steps.first?.complete, true)
    XCTAssertNil(steps.first?.detail)
  }
  #if os(iOS)
    private final class RunHistory: URLProtocol {
      override class func canInit(with request: URLRequest) -> Bool { true }
      override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
      override func stopLoading() {}
      override func startLoading() {
        XCTAssertEqual(request.httpMethod, "GET", "Reconciliation must never repeat a control")
        guard let url = request.url, url.path == "/api/issues/i/task-runs",
          request.value(forHTTPHeaderField: "Authorization") != nil
        else {
          client?.urlProtocol(self, didFailWithError: URLError(.timedOut))
          return
        }
        let response = HTTPURLResponse(
          url: url, statusCode: 200, httpVersion: nil, headerFields: nil)!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        let body = #"""
          [{"id":"source","agent_id":"a","issue_id":"i","status":"failed"},
           {"id":"old","agent_id":"a","issue_id":"i","status":"cancelled","attribution":{"rerun_of_task_id":"source"}}]
          """#
        client?.urlProtocol(self, didLoad: Data(body.utf8))
        client?.urlProtocolDidFinishLoading(self)
      }
    }

    @MainActor func testRerunUnlockRequiresCurrentEvidence() async throws {
      let config = URLSessionConfiguration.ephemeral
      config.protocolClasses = [RunHistory.self]
      let session = URLSession(configuration: config)
      defer { session.invalidateAndCancel() }
      let space: Space = try decode(#"{"id":"w","name":"Workspace"}"#)
      let user: Person = try decode(#"{"id":"receipt-test"}"#)
      let ws = Workspace(api: Client(transport: session), space: space, user: user)
      defer { ws.revoke("i") }
      let model = Discussion(ws, "i")
      let source: Run = try decode(
        #"{"id":"source","agent_id":"a","issue_id":"i","status":"failed"}"#)
      model.runs = [source]
      model.open(source.id)
      let key = model.runKey(source.id)
      ws.set(key, Draft(text: "Keep", priorRuns: ["source", "old"], pending: "again"), save: true)
      await model.reconcile(source)
      model.unlock(source)
      XCTAssertTrue(model.draft(source.id).locked, "A failed refresh cannot authorize unlock")

      ws.api.token = "test"
      await model.reconcile(source)
      XCTAssertTrue(model.canUnlock(source), "An old rerun is not a receipt")
      XCTAssertTrue(model.draft(source.id).locked)
      model.runs.append(
        try decode(
          #"{"id":"new","agent_id":"a","issue_id":"i","status":"running","attribution":{"rerun_of_task_id":"source"}}"#
        ))
      model.unlock(source)
      XCTAssertTrue(model.draft(source.id).locked, "A late match invalidates the unlock")
      model.runs.removeLast()
      model.open("old")
      model.open(source.id)
      XCTAssertFalse(model.canUnlock(source))
      await model.reconcile(source)
      model.unlock(source)
      let restored = Workspace(api: ws.api, space: space, user: user).draft(key)
      XCTAssertFalse(restored.locked)
      XCTAssertNil(restored.priorRuns)
      XCTAssertEqual(restored.text, "Keep")
    }

    func testSessionAndQueryBoundaries() throws {
      let api = Client(token: "sample", workspace: "w")
      let req = try api.request("/api/issues", query: [Scope.created.rawValue: "me"])
      XCTAssertEqual(req.url?.query, "created_by_user_id=me")
      XCTAssertEqual(req.value(forHTTPHeaderField: "X-Workspace-ID"), "w")
      XCTAssertEqual(
        try api.request("/api/issues", query: [Scope.assigned.rawValue: "me"]).url?.query,
        "assignee_id=me")
      let post = try api.request(
        "/api/issues/id/comments", body: ["parent_id": "a", "content": "test"], key: "stable")
      XCTAssertEqual(post.value(forHTTPHeaderField: "Idempotency-Key"), "stable")
      XCTAssertFalse(
        String(decoding: try XCTUnwrap(post.httpBody), as: UTF8.self).contains("steer"))
    }
    @MainActor func testDraftIsolationAndRevoke() throws {
      let space: Space = try decode(#"{"id":"w","name":"Workspace"}"#)
      let user: Person = try decode(#"{"id":"test-user"}"#)
      let ws = Workspace(api: Client(), space: space, user: user)
      let model = Discussion(ws, "test-id", reply: "a")
      ws.set(model.target, Draft(text: "first"))
      model.reply = nil
      ws.set(model.target, Draft(text: "top"))
      ws.set(model.runKey("b"), Draft(text: "pending", request: "id"))
      model.carry("b")
      XCTAssertEqual(model.draft.text, "top")
      ws.set(model.runKey("b"), Draft(text: "unposted"))
      model.carry("b")
      XCTAssertEqual(model.draft.text, "top\nunposted")
      model.reply = "a"
      XCTAssertEqual(model.draft.text, "first")
      ws.revoke("test-id")
      XCTAssertTrue(model.draft.text.isEmpty)
    }
  #endif
}
