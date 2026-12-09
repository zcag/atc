# iOS app

`ios/` holds atc for iPhone and iPad: a thin shell around your atc server's page, like the Android app
([android.md](android.md)) but with less around it, since iOS lets an app do less. On an iPad the page shows its
wide layout, in portrait too.

## What it does

- **The page.** A web view on your server. Links to other hosts open in Safari; atc's own files download into the
  share sheet. Home Screen quick actions: Assistant, Sessions, Change server.
- **Pairing.** Scan the QR code from `atc pair` or Settings › Devices with the Camera app: it opens the app's
  `atc://pair?...` link, and the device gets its own token, which Devices lists and can revoke. Or enter the
  address on the first screen and sign in with a token. `atc://open?path=/%23/s/<id>` opens a page.
- **Private certificates.** A pairing carries the fingerprint of the server's authority, checked before the code
  is sent. Entering the address by hand, the app asks once whether to trust the authority, shown with its
  fingerprint; `/app/ca.crt` (see [android.md](android.md)) is offered first when the server's chain validates
  against it. Renewals keep working.
- **Notifications.** Through Apple's push service: the app registers `apns:<device token>` with
  `POST /api/push/register`, and atc sends to it with your APNs key. A session's push has a reply field that sends
  to the session; a permission has Allow once (after Face ID or the passcode) and Deny; a question opens the
  session. A ring from `atc call` opens the call. A push for the open app lands in Notification Center only, since
  the page shows the same thing.
- **Calls** go through the page, as in a browser.
- **Page size.** The page is drawn at 85% on an iPad (100% on an iPhone); Settings › atc › Page size changes it, and so do Cmd + and Cmd - (Cmd 0 for 100%) with a keyboard. Edge swipes and the page bouncing as a whole are off: the page has its own navigation and scrolling.

Not on iOS: the digital assistant on the side key, the home-screen widget, sharing into atc, and the app updating
itself (TestFlight does that).

## Build

On a Mac with Xcode and [XcodeGen](https://github.com/yonaskolb/XcodeGen) (`brew install xcodegen`); the Xcode
project is generated from `ios/project.yml` and not committed.

```sh
make ios              # archive, signed automatically
make ios-testflight   # archive and upload to TestFlight
```

Signing and the upload use an App Store Connect API key (App Manager): `~/.config/atc/ios/asc.env` (or
`IOS_SECRETS=DIR`) sets `TEAM_ID`, `ASC_KEY_ID`, `ASC_ISSUER` and `ASC_KEY`, the path of the `.p8`. Change the
bundle id in `ios/project.yml` (and `ATC_APNS_TOPIC`) to one your team owns. Over ssh, where the login keychain stays locked, `asc.env` can also set `KEYCHAIN` and `KEYCHAIN_PASSWORD`: a keychain of its own holding the Apple Development and Apple Distribution identities, which `make ios` unlocks before building.

The server needs an APNs key from the same team (Certificates, Identifiers & Profiles › Keys, Apple Push
Notifications service) in atc's environment: `ATC_APNS_KEY` (the `.p8` file), `ATC_APNS_KEY_ID`,
`ATC_APNS_TEAM_ID`, and `ATC_APNS_TOPIC` when the bundle id is not `io.github.zcag.atc`. Settings › Phone
notifications says when an iOS device is registered without it.

## Tested

`ios/AtcUITests` pairs through an `atc://pair` link from a private atc and takes screenshots of the sessions in
both orientations:

```sh
TEST_RUNNER_ATC_PAIR="$(atc pair --json | jq -r .payload)" \
  xcodebuild -project ios/Atc.xcodeproj -scheme Atc -destination 'platform=iOS Simulator,name=iPad Air 11-inch (M4)' test
```

`TouchTests` drives the page by touch against an atc without sign-in, such as the demo (`test/demo/run.sh`, on Linux;
forward its port to the Mac): a sideways swipe never pans the page, one tap opens a session, the list's edge drags
and a double tap puts it back, a long press opens a row's menu.

```sh
TEST_RUNNER_ATC_SERVER=http://127.0.0.1:7399 \
  xcodebuild -project ios/Atc.xcodeproj -scheme Atc -destination 'platform=iOS Simulator,name=iPad Air 11-inch (M4)' \
  -only-testing:AtcUITests/TouchTests test
```

On the iPad Air 11-inch simulator (iOS 26.5): pairing, the page in both orientations clear of the status bar and
the home indicator, and a permission push in the server's APNs shape. Not tried there: a real APNs delivery, the
trust prompt, the actions, a call.
