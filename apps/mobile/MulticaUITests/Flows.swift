import XCTest

final class Flows: XCTestCase {
  let app = XCUIApplication()
  override func setUpWithError() throws {
    continueAfterFailure = false
  }
  func button(_ id: String) -> XCUIElement { app.buttons[id].firstMatch }
  @discardableResult func wait(
    _ item: XCUIElement, file: StaticString = #filePath, line: UInt = #line
  ) -> XCUIElement {
    XCTAssertTrue(
      item.exists || item.waitForExistence(timeout: 8), item.description, file: file, line: line)
    return item
  }
  func tap(_ id: String, file: StaticString = #filePath, line: UInt = #line) {
    wait(button(id), file: file, line: line).tap()
  }
  func fill(_ id: String, _ value: String) {
    let field = wait(app.descendants(matching: .any).matching(identifier: id).firstMatch)
    field.tap()
    field.typeText(value)
  }
  func shot(_ label: String) {
    let a = XCTAttachment(screenshot: app.screenshot())
    a.name = label
    a.lifetime = .keepAlways
    add(a)
  }
  func launch(live: Bool = false, reset: Bool = true, language: String = "en") throws {
    let key = live ? "MULTICA_LOCAL_PORT" : "MULTICA_FIXTURE_PORT"
    let port = try unwrapOrSkip(ProcessInfo.processInfo.environment[key])
    app.launchEnvironment = ["MULTICA_TEST_PORT": port, "MULTICA_TEST_RESET": reset ? "1" : "0"]
    app.launchArguments = [
      "-AppleLanguages", "(" + language + ")", "-AppleLocale", language == "en" ? "en_US" : "zh_CN",
    ]
    app.launch()
    if reset {
      fill("email", live ? "dev@localhost" : "demo@example.com")
      tap("login")
      fill("code", live ? "888888" : "123456")
      tap("login")
    }
    if !live { tap("workspace-studio") }
    wait(button("mine"))
  }
  func unwrapOrSkip(_ value: String?) throws -> String {
    guard let value else { throw XCTSkip("Requires a local server. See apps/mobile/README.md.") }
    return value
  }
  func testLocalAPI() throws {
    try launch(live: true)
    tap("mine")
    tap("new")
    let title = "Weekly feedback \(Int(Date().timeIntervalSince1970))"
    fill("title", title)
    tap("create")
    tap("receipt")
    wait(app.staticTexts[title])
    fill("composer", "Review the weekly notes")
    tap("send")
    wait(app.staticTexts["Review the weekly notes"])
    shot("Local-API")
    app.terminate()
    try launch(live: true, reset: false)
    tap("mine")
    wait(app.buttons.containing(NSPredicate(format: "label CONTAINS %@", title)).firstMatch)
  }

  func testInboxAndSquad() throws {
    try launch()
    wait(button("note-0"))
    shot("Inbox")
    app.segmentedControls.buttons.element(boundBy: 1).tap()
    tap("note-0")
    tap("photo")
    tap("closePhoto")
    fill("composer", "Monday at nine")
    tap("clearReply")
    fill("composer", "Keep our time zone")
    tap("reply-early")
    tap("mention")
    tap("pick-Lin")
    tap("reply-c0")
    tap("send")
    wait(app.staticTexts["Monday at nine"])
    shot("Discussion")
    app.navigationBars.buttons.element(boundBy: 0).tap()
    XCTAssertFalse(button("note-0").exists)
    tap("new")
    fill("title", "Review this week’s feedback")
    tap("assignee")
    tap("pick-Research")
    tap("create")
    wait(button("receipt"))
    shot("My-Issues")
    tap("spaces")
    tap("workspace-atlas")
    wait(app.staticTexts["No notifications"])
    tap("spaces")
    tap("workspace-studio")
    wait(button("note-1"))
    tap("spaces")
    tap("logout")
    app.alerts.buttons["Sign out"].tap()
    wait(button("login"))
  }

  func testAssignedAndReconnect() throws {
    try launch()
    tap("mine")
    wait(button("issue-i1"))
    app.segmentedControls.buttons.element(boundBy: 1).tap()
    wait(button("issue-i3"))
    XCTAssertFalse(button("issue-i1").exists)
    tap("issue-i3")
    tap("reconnect")
    wait(button("run-wait"))
    app.swipeDown()
    app.swipeUp()
    tap("history")
    tap("run-wait")
    XCTAssertFalse(button("send").exists)
    tap("back")
    tap("run-done")
    wait(app.staticTexts["The selection now survives a relaunch."])
    XCTAssertFalse(button("stop").exists)
    shot("Result")
  }

  func testReceiptAndAccess() throws {
    try launch()
    tap("note-1")
    tap("mention")
    tap("pick-Lin")
    fill("composer", "uncertain")
    tap("send")
    wait(app.staticTexts["Original comment removed"])
    tap("Check receipt")
    wait(app.descendants(matching: .any).matching(identifier: "composer").firstMatch)
    wait(app.staticTexts["@Lin uncertain"])
    tap("history")
    tap("run-b")
    wait(app.staticTexts["Run unavailable"])
    XCTAssertFalse(button("stop").exists)
    tap("return")
    tap("run-a")
    fill("composer", "lost")
    tap("send")
    wait(button("note-0"))
    XCTAssertFalse(button("note-1").exists)
  }

  func testControlResponses() throws {
    try launch()
    tap("note-2")
    tap("run-denied")
    tap("stop")
    app.alerts.buttons["Stop run"].tap()
    wait(app.staticTexts["You can’t stop this run."])
    XCTAssertFalse(button("stop").exists)
    tap("history")
    tap("run-source")
    tap("again")
    app.alerts.buttons["Run again"].tap()
    wait(button("stop"))
    tap("back")
    wait(button("run-direct"))
  }

  func testMissingControlReceipts() throws {
    try launch()
    tap("note-4")
    tap("run-unstopped")
    fill("composer", "Keep the original draft")
    tap("stop")
    app.alerts.buttons["Stop run"].tap()
    wait(button("verify"))
    XCTAssertFalse(button("unlock").exists)
    tap("verify")
    wait(button("unlock"))
    XCTAssertFalse(button("stop").exists)
    shot("Stop-check")
    tap("unlock")
    wait(button("stop"))
    XCTAssertTrue(wait(button("send")).isEnabled)

    tap("history")
    tap("run-original")
    tap("again")
    app.alerts.buttons["Run again"].tap()
    tap("verify")
    wait(button("unlock"))
    app.terminate()
    try launch(reset: false, language: "zh-Hans")
    tap("note-4")
    tap("history")
    tap("run-sibling")
    XCTAssertFalse(button("again").exists)
    tap("active")
    wait(button("verify"))
    XCTAssertFalse(button("unlock").exists)
    tap("verify")
    wait(button("unlock"))
    XCTAssertEqual(button("unlock").label, "确认解锁")
    shot("Rerun-check")
    tap("unlock")
    wait(button("again"))
    tap("back")
    tap("run-sibling")
    wait(button("again"))
    shot("Rerun-restored")
  }

  func testRuntime() throws {
    try launch()
    tap("mine")
    tap("issue-i1")
    wait(button("run-a"))
    shot("Parallel")
    tap("history")
    tap("run-old")
    tap("active")
    wait(button("stop"))
    shot("Runtime")
    fill("composer", "Merge repeat requests")
    tap("send")
    tap("verify")
    wait(app.staticTexts["Read by agent"])
    tap("stop")
    wait(app.alerts.buttons["Stop run"])
    shot("Stop")
    app.alerts.buttons["Stop run"].tap()
    tap("verify")
    tap("again")
    app.alerts.buttons["Run again"].tap()
    tap("verify")
    wait(button("stop"))
    tap("back")
    wait(button("run-new"))
    wait(button("run-b"))
    tap("run-locked")
    XCTAssertFalse(button("stop").exists)
    tap("return")
    tap("history")
    tap("run-purged")
    wait(app.staticTexts["Log cleared"])
  }

  func testDeliveryAndRace() throws {
    try launch(language: "zh-Hans")
    tap("note-1")
    tap("run-a")
    fill("composer", "timeout")
    tap("send")
    tap("retry")
    wait(app.staticTexts["智能体已读取"])
    shot("Delivery")
    fill("composer", "ended")
    tap("send")
    tap("carry")
    wait(button("send"))
    XCTAssertFalse(button("clearReply").exists)
    tap("send")
    wait(app.staticTexts["ended"])
  }
}
