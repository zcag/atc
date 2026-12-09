import XCTest

/// By touch, against a private atc with no sign-in (TEST_RUNNER_ATC_SERVER, e.g. the demo in test/demo): the page
/// never pans sideways, one tap opens a session, the list's edge can be dragged, a long press opens a row's menu.
final class TouchTests: XCTestCase {
    private var app: XCUIApplication!

    override func setUpWithError() throws {
        let server = try XCTUnwrap(ProcessInfo.processInfo.environment["ATC_SERVER"], "ATC_SERVER")
        continueAfterFailure = true
        XCUIDevice.shared.orientation = .portrait
        app = XCUIApplication()
        app.launchArguments = ["-server", server]
        app.launch()
        XCTAssert(page.buttons["Search and commands"].waitForExistence(timeout: 20), "the page loaded")
        sleep(2)
    }

    private var page: XCUIElement { app.webViews.firstMatch }

    func testNoSidewaysPan() {
        let row = page.buttons.matching(NSPredicate(format: "label CONTAINS 'Checkout errors after the deploy devbox'")).firstMatch
        XCTAssert(row.waitForExistence(timeout: 5), "a session with pages")
        row.tap()
        sleep(2)
        for orientation in [UIDeviceOrientation.portrait, .landscapeLeft] {
            XCUIDevice.shared.orientation = orientation
            sleep(3)
            let anchor = page.buttons["Search and commands"]
            let before = anchor.frame
            for y in [0.1, 0.5, 0.9] {
                page.coordinate(withNormalizedOffset: CGVector(dx: 0.8, dy: y)).press(forDuration: 0.05, thenDragTo: page.coordinate(withNormalizedOffset: CGVector(dx: 0.1, dy: y)))
            }
            sleep(1)
            XCTAssertEqual(anchor.frame.minX, before.minX, accuracy: 1, "the page panned sideways in \(orientation.rawValue)")
            shot("swiped-\(orientation.rawValue)")
        }
        XCUIDevice.shared.orientation = .portrait
    }

    func testOneTapOpensASession() {
        let row = page.buttons.matching(NSPredicate(format: "label CONTAINS 'Fix the coupon crash devbox'")).firstMatch
        XCTAssert(row.waitForExistence(timeout: 5), "a session row")
        row.tap()
        XCTAssert(page.descendants(matching: .any)["Session menu"].waitForExistence(timeout: 5), "one tap opened the session")
        shot("session")
        page.descendants(matching: .any)["Session menu"].tap()
        sleep(1)
        shot("session-menu")
    }

    func testDragTheListEdge() {
        let row = page.buttons.matching(NSPredicate(format: "label CONTAINS 'Fix the coupon crash devbox'")).firstMatch
        XCTAssert(row.waitForExistence(timeout: 5))
        row.tap()
        XCTAssert(page.descendants(matching: .any)["Session menu"].waitForExistence(timeout: 5))
        sleep(1)
        let grip = page.descendants(matching: .any)["Resize the list"]
        XCTAssert(grip.exists, "the list's edge")
        grip.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).doubleTap()
        sleep(1)
        let before = grip.frame.midX
        let at = grip.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
        at.press(forDuration: 0.1, thenDragTo: at.withOffset(CGVector(dx: 120, dy: 0)))
        sleep(1)
        XCTAssertGreaterThan(grip.frame.midX, before + 60, "dragging the list's edge widened it")
        shot("list-dragged")
        grip.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).doubleTap()
        sleep(1)
        XCTAssertEqual(grip.frame.midX, before, accuracy: 2, "a double tap put it back")
    }

    func testLongPressOpensTheRowMenu() {
        let row = page.buttons.matching(NSPredicate(format: "label CONTAINS 'Fix the coupon crash devbox'")).firstMatch
        XCTAssert(row.waitForExistence(timeout: 5))
        row.press(forDuration: 0.8)
        sleep(1)
        shot("long-press")
        XCTAssert(page.descendants(matching: .any)["Rename…"].exists, "the row's menu opened")
    }


    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }
}
