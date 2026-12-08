import XCTest

/// Against a private atc (docs/ios.md): pair through an atc://pair link, see the sessions, open one. Run with
/// TEST_RUNNER_ATC_PAIR (the link `atc pair` prints) in xcodebuild's environment.
final class SmokeTests: XCTestCase {
    func testPairAndSessions() throws {
        let link = try XCTUnwrap(ProcessInfo.processInfo.environment["ATC_PAIR"], "ATC_PAIR")
        let springboard = XCUIApplication(bundleIdentifier: "com.apple.springboard")
        let app = XCUIApplication()
        app.launch()
        XCTAssert(app.textFields.firstMatch.waitForExistence(timeout: 5), "the setup screen")
        shot("setup")

        app.open(try XCTUnwrap(URL(string: link)))
        let allow = springboard.buttons["Allow"]
        if allow.waitForExistence(timeout: 5) { allow.tap() }
        XCTAssert(app.webViews.firstMatch.waitForExistence(timeout: 15), "the page opened")
        sleep(5)
        shot("sessions")

        XCUIDevice.shared.orientation = .landscapeLeft
        sleep(4)
        shot("sessions-landscape")
        XCUIDevice.shared.orientation = .portrait
    }

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }
}
