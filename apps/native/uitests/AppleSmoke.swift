import UIKit
import XCTest

final class AppleSmoke: XCTestCase {
    private var app: XCUIApplication!
    private var fixture: [String: String]!

    override func setUpWithError() throws {
        continueAfterFailure = false
        let url = try XCTUnwrap(Bundle(for: Self.self).url(forResource: "Fixture", withExtension: "plist"))
        fixture = try PropertyListDecoder().decode([String: String].self, from: Data(contentsOf: url))
        app = XCUIApplication(bundleIdentifier: try XCTUnwrap(fixture["bundle"]))
        app.launch()
    }

    private func wait(_ element: XCUIElement, file: StaticString = #filePath, line: UInt = #line) {
        XCTAssertTrue(element.waitForExistence(timeout: 15), "Expected \(element)", file: file, line: line)
    }

    private func control(_ title: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label == %@ OR identifier == %@", title, title)).firstMatch
    }

    private func capture(_ name: String) {
        let attachment = XCTAttachment(screenshot: app.screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }

    private func replace(_ field: XCUIElement, with text: String) {
        wait(field)
        field.tap()
        if let value = field.value as? String, value != field.placeholderValue, !value.isEmpty {
            field.press(forDuration: 0.8)
            let selectAll = app.descendants(matching: .any)["Select All"].firstMatch
            if selectAll.waitForExistence(timeout: 2) {
                selectAll.tap()
            } else {
                field.typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: value.count))
            }
        }
        field.typeText(text)
    }

    private var address: XCUIElement {
        app.textFields.matching(NSPredicate(format: "label == %@ OR placeholderValue == %@ OR identifier == %@", "Server address", "https://dex.example.com", "server-address")).firstMatch
    }

    private func connect(_ origin: String) {
        replace(address, with: origin)
        control("Connect").tap()
    }

    private var tokenInput: XCUIElement {
        app.secureTextFields.matching(NSPredicate(format: "identifier == %@ OR label == %@", "server-token", "Access token")).firstMatch
    }

    private func signIn(_ token: String) {
        replace(tokenInput, with: token)
        tokenInput.typeText("\n")
        let dismiss = app.sheets["Save Password?"].buttons["Not Now"].firstMatch
        if dismiss.waitForExistence(timeout: 4) {
            dismiss.tap()
            if !dismiss.waitForNonExistence(timeout: 3), dismiss.isHittable {
                dismiss.tap()
            }
        }
    }

    private var composer: XCUIElement {
        app.webViews.textViews["Message Dex QA"].firstMatch
    }

    private var sendButton: XCUIElement { app.webViews.buttons["Send message"].firstMatch }

    private func openChat() {
        wait(composer)
        XCTAssertFalse(app.webViews.buttons["Open menu"].exists)
    }

    private func send(_ message: String) {
        wait(composer)
        composer.tap()
        composer.typeText(message)
        submit(message)
    }

    private func submit(_ message: String) {
        XCTAssertTrue(sendButton.wait(for: \.isEnabled, toEqual: true, timeout: 10))
        sendButton.tap()
        waitForReply(to: message)
    }

    private func reply(to message: String) -> XCUIElement {
        app.webViews.staticTexts.matching(NSPredicate(format: "label CONTAINS %@ OR value CONTAINS %@", "echo: " + message, "echo: " + message)).firstMatch
    }

    private func waitForReply(to message: String) {
        if !reply(to: message).waitForExistence(timeout: 15) {
            capture("20-missing-reply")
            XCTFail("Expected an echo reply in the embedded chat. \(app.debugDescription)")
        }
    }

    private struct Session: Decodable {
        let id: Int64
    }

    private struct History: Decodable {
        struct Item: Decodable {
            struct Attachment: Decodable {
                let id: String
                let mimeType: String
                let size: Int
            }
            let text: String?
            let model: String?
            let attachments: [Attachment]?
        }
        let items: [Item]
    }

    private func api(_ path: String, json: [String: String]? = nil) async throws -> Data {
        let origin = try XCTUnwrap(fixture["primary"])
        let token = try XCTUnwrap(fixture["token"])
        let url = try XCTUnwrap(URL(string: origin + "/api/bots/default" + path))
        var request = URLRequest(url: url, timeoutInterval: 5)
        request.setValue("Bearer " + token, forHTTPHeaderField: "Authorization")
        if let json {
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONEncoder().encode(json)
        }
        let (data, response) = try await URLSession.shared.data(for: request)
        XCTAssertEqual((response as? HTTPURLResponse)?.statusCode, json == nil ? 200 : 202)
        return data
    }

    private func hasCommittedEcho(_ message: String, session: Int64) async throws -> Bool {
        let data = try await api("/sessions/\(session)/history?before=999999999")
        let history = try JSONDecoder().decode(History.self, from: data)
        return history.items.contains { $0.model == "faux/echo" && $0.text == "echo: " + message }
    }

    // The empty workspace changes layout on its first message. Measure an existing chat.
    private func seedViewportChat() async throws -> String {
        let data = try await api("/sessions/main")
        let session = try JSONDecoder().decode(Session.self, from: data).id
        let marker = "baseline\(UUID().uuidString.prefix(6))"
        _ = try await api("/sessions/\(session)/messages", json: ["id": UUID().uuidString, "text": marker])
        return marker
    }

    @MainActor
    func testUserCanSendWithoutZoomingInDex() async throws {
        let marker = try await seedViewportChat()
        connect(try XCTUnwrap(fixture["primary"]))
        signIn(try XCTUnwrap(fixture["token"]))
        openChat()
        wait(reply(to: marker))
        wait(sendButton)
        let baseline = [composer.frame, sendButton.frame]
        composer.tap()
        let tutorial = app.buttons["Continue"].firstMatch
        if tutorial.exists && tutorial.isHittable { tutorial.tap() }
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        let message = "viewport" + UUID().uuidString.prefix(6).lowercased()
        composer.typeText(message)
        assertHorizontalBounds(baseline)
        submit(message)
        assertHorizontalBounds(baseline)
    }

    private func assertHorizontalBounds(_ baseline: [CGRect]) {
        for (expected, actual) in zip(baseline, [composer.frame, sendButton.frame]) {
            XCTAssertFalse(actual.isEmpty)
            XCTAssertEqual(actual.minX, expected.minX, accuracy: 2)
            XCTAssertEqual(actual.maxX, expected.maxX, accuracy: 2)
        }
    }

    @MainActor
    func testUserCanSendWithoutZoomingInSafari() async throws {
        let marker = try await seedViewportChat()
        let origin = try XCTUnwrap(fixture["primary"])
        app = XCUIApplication(bundleIdentifier: "com.apple.mobilesafari")
        app.open(try XCTUnwrap(URL(string: origin + "/b/default")))
        wait(app.webViews.staticTexts["Sign in to dex"].firstMatch)
        let tip = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", "View Bookmarks, Share Menu")).firstMatch
        if tip.exists {
            app.windows.firstMatch.coordinate(withNormalizedOffset: CGVector(dx: 0.907, dy: 0.710)).tap()
        }
        replace(app.webViews.secureTextFields.firstMatch, with: try XCTUnwrap(fixture["token"]))
        app.webViews.buttons["Sign in"].tap()
        wait(app.webViews.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "echo: " + marker)).firstMatch)
        checkChatViewport(in: app, dismissBeforeSend: false)
    }

    func testUserCannotConnectToUntrustedTLS() throws {
        wait(control("Connect to Dex"))
        capture("01-first-launch")
        connect(try XCTUnwrap(fixture["primary"]))
        wait(control("Retry"))
        XCTAssertFalse(tokenInput.exists)
        capture("02-untrusted-tls")
        control("Retry").tap()
        wait(control("Retry"))
        XCTAssertFalse(tokenInput.exists)
    }

    @MainActor
    func testUserConnectsSignsInAndCatchesUpAfterBackground() async throws {
        connect(try XCTUnwrap(fixture["open"]))
        wait(control("Retry"))
        // Only the trusted local DexShellWebView may exist when a server without auth is rejected.
        XCTAssertFalse(composer.exists)
        capture("03-no-auth-rejected")
        connect(try XCTUnwrap(fixture["primary"]))
        wait(tokenInput)
        capture("04-sign-in")
        signIn("qa-invalid-token")
        wait(control("The access token is not valid or has expired. Try again."))
        signIn(try XCTUnwrap(fixture["token"]))
        openChat()
        let marker = String(UUID().uuidString.prefix(8))
        let foreground = "Apple QA foreground " + marker
        send(foreground)
        capture("05-echo")
        let data = try await api("/sessions/main")
        let session = try JSONDecoder().decode(Session.self, from: data).id
        let sameSession = try await hasCommittedEcho(foreground, session: session)
        XCTAssertTrue(sameSession, "The UI must show the session that the QA client will write to.")

        XCUIDevice.shared.press(.home)
        XCTAssertTrue(app.wait(for: .runningBackground, timeout: 10) || app.state == .runningBackgroundSuspended)
        let background = "Apple QA produced in background " + marker
        _ = try await api("/sessions/\(session)/messages", json: [
            "id": UUID().uuidString.lowercased(), "text": background,
        ])
        let deadline = ContinuousClock.now + .seconds(20)
        var committed = false
        while ContinuousClock.now < deadline {
            committed = try await hasCommittedEcho(background, session: session)
            if committed { break }
            try await Task.sleep(for: .milliseconds(200))
        }
        XCTAssertTrue(committed, "The background answer must be committed before the app comes to the foreground.")
        XCTAssertTrue(app.state == .runningBackground || app.state == .runningBackgroundSuspended)
        app.activate()
        waitForReply(to: background)
        capture("06-background-catch-up")
        verifyDirectBoardTap()
    }

    private func verifyDirectBoardTap() {
        let menu = app.webViews.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Show sidebar")).firstMatch
        let openedDrawer = menu.waitForExistence(timeout: 3)
        if openedDrawer {
            menu.tap()
            wait(app.webViews.links["Settings"].firstMatch)
            capture("17-drawer-open")
        }
        let board = app.webViews.links.matching(NSPredicate(format: "label == %@ OR label BEGINSWITH %@", "Board", "Board")).firstMatch
        wait(board)
        if openedDrawer {
            // iOS 27.3 WKWebView AXUIElement reports "Activation point invalid" for Board/Artifacts
            // inside the mobile drawer scroll container even though visual touch hits cleanly.
            // Tap the element's computed center (no hardcoded screen coordinates).
            board.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).tap()
        } else {
            if !board.isHittable {
                capture("17-board-not-hittable")
                XCTFail("Expected Board link to be hittable before direct tap. \(app.debugDescription)")
                return
            }
            board.tap()
        }
        let search = app.webViews.descendants(matching: .any).matching(
            NSPredicate(format: "label == %@ OR placeholderValue == %@", "Search tasks", "Search tasks")
        ).firstMatch
        if !search.waitForExistence(timeout: 15) {
            capture("17-board-direct-tap-failed")
            XCTFail("Expected Board Search tasks after Board link tap. \(app.debugDescription)")
            return
        }
        XCTAssertFalse(composer.exists, "Board link tap must navigate away from Chat.")
        capture("17-board-direct-tap")
    }

    private func openSettings() {
        let menu = app.webViews.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Show sidebar")).firstMatch
        if menu.waitForExistence(timeout: 3) {
            menu.tap()
        }
        let settings = app.webViews.links.matching(NSPredicate(format: "label BEGINSWITH %@", "Settings")).firstMatch
        wait(settings)
        settings.tap()
        wait(app.webViews.staticTexts["Bot defaults"].firstMatch)
    }

    private func switchWorkspaceFromSettings() {
        XCTAssertFalse(control("Change address").exists, "Chat must not have a connection toolbar.")
        openSettings()
        let switcher = app.webViews.links["Switch workspace"].firstMatch
        wait(switcher)
        capture("16-workspace-switcher")
        switcher.tap()
        let add = app.descendants(matching: .any).matching(
            NSPredicate(format: "label == %@ OR identifier == %@", "Add server", "add-server-button")
        ).firstMatch
        wait(add)
        add.tap()
        wait(address)
    }

    func testUserSwitchesAndForgetsTheServer() throws {
        let primary = try XCTUnwrap(fixture["primary"])
        let alternate = try XCTUnwrap(fixture["alternate"])
        let token = try XCTUnwrap(fixture["token"])
        connect(primary)
        wait(tokenInput)
        wait(address)
        // Only the trusted local DexShellWebView may exist before sign-in; no remote workspace composer.
        XCTAssertFalse(composer.exists)
        signIn(token)
        openChat()
        app.terminate()
        app.launch()
        wait(composer)
        XCTAssertFalse(tokenInput.exists)

        switchWorkspaceFromSettings()
        connect(alternate)
        wait(tokenInput)
        capture("07-switched-sign-in")
        signIn(token)
        openChat()

        // A server without a Settings link can still open the native switcher.
        app.open(try XCTUnwrap(URL(string: "dex-workspace://settings")))
        let forget = app.descendants(matching: .any).matching(
            NSPredicate(format: "label == %@ OR identifier == %@", "Forget " + alternate, "workspace-item-" + alternate + "-forget")
        ).firstMatch
        wait(forget)
        forget.tap()
        wait(address)
        let cleared = NSPredicate(format: "NOT (value CONTAINS %@)", alternate)
        let forgotten = XCTNSPredicateExpectation(predicate: cleared, object: address)
        XCTAssertEqual(XCTWaiter.wait(for: [forgotten], timeout: 15), .completed)
        app.terminate()
        app.launch()
        wait(control("Connect to Dex"))
        capture("08-forgotten")
        connect(alternate)
        wait(tokenInput)
        capture("09-forgotten-sign-in")
    }

    @MainActor
    func testUserAttachesAndSendsAnImage() async throws {
        connect(try XCTUnwrap(fixture["primary"]))
        signIn(try XCTUnwrap(fixture["token"]))
        openChat()
        app.webViews.buttons["Attach files"].tap()
        let chooseFiles = app.buttons["Choose Files"].firstMatch
        if chooseFiles.waitForExistence(timeout: 4) { chooseFiles.tap() }
        let search = app.searchFields.firstMatch
        wait(search)
        search.tap()
        search.typeText("dex-qa-image")
        let picked = app.staticTexts.matching(NSPredicate(format: "label BEGINSWITH %@", "dex-qa-image")).firstMatch
        wait(picked)
        capture("15-attachment-picker")
        picked.tap()
        let confirm = app.buttons["Open"].firstMatch
        if confirm.waitForExistence(timeout: 3), confirm.isHittable { confirm.tap() }
        wait(app.webViews.buttons["Remove dex-qa-image.png"].firstMatch)
        capture("11-attachment-ready")

        let message = "Apple QA image " + String(UUID().uuidString.prefix(8))
        send(message)
        let data = try await api("/sessions/main")
        let session = try JSONDecoder().decode(Session.self, from: data).id
        let historyData = try await api("/sessions/\(session)/history?before=999999999")
        let history = try JSONDecoder().decode(History.self, from: historyData)
        let attachments = try XCTUnwrap(history.items.first { $0.text == message }?.attachments)
        XCTAssertEqual(attachments.count, 1)
        XCTAssertTrue(attachments.first?.mimeType.hasPrefix("image/") == true)
        let file = try XCTUnwrap(attachments.first)
        XCTAssertGreaterThan(file.size, 0)
        let uploaded = try await api("/uploads/\(file.id)")
        let image = try XCTUnwrap(UIImage(data: uploaded)?.cgImage)
        XCTAssertEqual(image.width, 2)
        XCTAssertEqual(image.height, 2)
        capture("12-attachment-sent")
    }

    func testUserSeesDifferentPromptsForLinksAndSilentOAuth() throws {
        connect(try XCTUnwrap(fixture["navigation"]))
        signIn(try XCTUnwrap(fixture["token"]))
        let link = app.webViews.links["Ordinary outside link"].firstMatch
        if !link.waitForExistence(timeout: 15) {
            capture("21-missing-navigation-link")
            XCTFail("Expected the link in the first workspace document. \(app.debugDescription)")
            return
        }
        link.tap()
        let alert = app.alerts.firstMatch
        wait(alert.staticTexts["Open Link in Browser?"])
        wait(alert.buttons["Open Browser"])
        capture("13-external-link-confirm")
        alert.buttons["Cancel"].tap()

        app.webViews.buttons["Start scripted OAuth"].tap()
        wait(alert.staticTexts["Navigation Blocked"])
        wait(alert.staticTexts["To complete OAuth, open Dex in your browser and restart OAuth there."])
        wait(alert.buttons["Open Browser"])
        capture("14-oauth-open-dex-prompt")
        alert.buttons["Cancel"].tap()
        wait(link)
    }
}
