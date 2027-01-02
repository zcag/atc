# Android app and notifications

`android/` holds a small Android app that shows your atc server's page and adds what a browser
cannot: notifications, calls, and being your phone's digital assistant: holding the side key, even
on the lock screen, opens a screen with the call to the assistant one tap away, what waits on you,
and your sessions beside it.

## Install

`atc app update` downloads the latest app and call characters from atc's releases (`atc setup` offers the app, and fetches the characters either way), and the server
offers it at `/app/`. Settings › Devices shows a QR code to its download. The app checks that folder
and updates itself, and only installs an update signed like the app you have. An update waits while a call is on or the phone is on Android Auto, and goes on when you are next in the app. The folder is
`~/.local/share/atc/app`, or `ATC_APP_DIR`; a build of your own (`make android`) goes there too.

To build it you need the Android SDK and a JDK 17, from a source checkout:

```sh
make android                                      # builds android/dist/atc.apk and version.json
make android-publish APP_HOST=<machine>           # copies them to ~/.local/share/atc/app on that machine
```

Release builds are signed with the key in the `atc.secrets` folder (`keystore.env`), which you point
at with `atc.secrets=<folder>` in `~/.gradle/gradle.properties`.

## Pairing

On the setup screen tap Scan QR and scan the code from `atc pair` or Settings › Devices on a device
already logged in, or open the `atc://pair?...` link. The phone gets its own token, kept hashed on
the server, and appears under Devices with its last seen time and Revoke. The address field stays for
a server you log in to with a token.

## Setting up the phone

After the first server, a checklist shows the digital assistant role, sharing what's on the screen, battery exemption, links,
microphone, notifications and the push distributor, each with its state and a button to its system
screen. Back twice › Set up this phone, or Settings › Devices, reopens it.

## Foldables

The app tells the page where the hinge is and whether the phone stands half folded, so columns meet at it and, half folded, a
page fills the upper half and its conversation the lower. On a call the face takes one half and the captions and buttons the other.
Drag the line between two columns to move it, double tap it to put it back; half folded it stays on the hinge.

## atc links

`atc://open?path=/%23/s/<id>` opens a page on the server the phone uses, on any build. To also handle
your server's `https` links, build with its host: `atc.appLinkHost=atc.example` in
`~/.gradle/gradle.properties`, or `APP_LINK_HOST=atc.example` in `app.env` in the `atc.secrets` folder
(next to the signing key's `keystore.env`). Without one the app claims no `https` links. Android does
not verify a private host, so turn it on once: the checklist's Links row, or Settings › Apps › atc ›
Set as default › Supported web addresses.

## Private certificates

If your server uses a certificate from its own authority (Caddy's `tls internal`, a home CA), a
pairing carries its fingerprint, so the app trusts that authority with no prompt and refuses, loudly
and before sending the code, a server that presents anything else. Entering the address by hand
instead, the app asks once whether to trust it. Either way it then trusts the authority, so renewals
keep working. Put the authority's certificate in the app folder as `ca.crt` (for Caddy:
`pki/authorities/local/root.crt` in its data folder); without it the app trusts the top certificate
the server sends, which breaks when that one rotates. A fingerprint needs `ATC_PUBLIC_URL`, or the
page opened on the https address, so atc knows which server to look at.

## Notifications

Notifications use [UnifiedPush](https://unifiedpush.org): install a distributor such as the
[ntfy](https://ntfy.sh) app, point it at your ntfy server, and the atc app registers with atc on its
own. You get a notification when:

- a session stops on a permission or a question;
- a session answers what you wrote to it, once per message, with the start of its reply. Turns that another
  session or a schedule started end without one, and so do pages a session shows you;
- an agent tells you something with `atc notify`;
- the assistant calls.

There is none while you use atc or have that session open, except for calls and `atc notify --urgent`. A
notification goes away once you open the session or write to it, or when it no longer asks. A session that has
waited on you for 15 minutes is said once on WhatsApp too, when atc has it.

The app tells atc each time a push reaches it. When one goes unconfirmed for 5 minutes (the phone is
offline, or the distributor lost its connection to the server), atc says so on WhatsApp if it has
WhatsApp, and in Settings and `atc doctor` under Phone notifications; and again once pushes get
through. An app from before this has never confirmed one, so atc doesn't watch it.

A distributor can also stay running with its connection silently gone. With `ATC_PUSH_REVIVER` set to a
command of yours, atc doesn't stop at telling you: when a phone has heard nothing for 10 minutes it runs
that command with the phone's name (its model, as the app registered it), at most once per 30 minutes per
phone. The command restarts the distributor however it can reach the phone (over adb, say) and exits
non-zero when it can't. A distributor that reconnects gets the pushes it missed, so atc then tells you in
one line that it restarted it and pushes get through again, or, 10 minutes on with nothing heard, that
the restart didn't help. When the command fails you get the message above, with its reason.

## Share to atc

Share a link, text, screenshot or file from any app and choose atc. It opens a screen to say what
Claude should do with it and where: a new session in a folder you pick on any of your machines,
optionally in its own git worktree, or a running session.

## Widget and Quick Settings tile

The home-screen widget lists sessions that need you, are your turn or are working, most urgent first,
kept current by a silent push (and a refresh button); tap one to open it. Its mic button and the
**Talk to assistant** tile open the assistant, and the tile shows how many sessions need you.

## The assistant on the side key

Choose atc under Settings → Apps → Default apps → Digital assistant app. Holding the side key then
opens the assistant screen; on a call, it opens the call. Its assistant line opens the session named
`assistant` in `ATC_ASSIST_DIR` (default: `~/.local/share/atc/assistant`), starting or resuming it as needed.

Holding it again on that screen calls the assistant, the same as its call button. A locked phone asks to unlock first. When the
call ends you are back in the app you were in; opened over atc itself, the screen gives way to the page that was there.

On an opened foldable or a phone on its side it is two pages meeting at the hinge: the sessions on the left, waiting, working
and recent together, and the call and the voice message on the right.

### Leaving a voice message

The microphone beside the call button leaves the assistant a message without a call. Hold it, talk and let go; sliding left
before you let go drops it. Or tap it, talk with your hands free, and tap again to send (**Discard** drops it). Other sound on
the phone pauses while you talk. **Sent to the assistant** shows once atc has the message, and then you are back in the app you were in.

If atc can't be reached, the screen says so and stays. The recording is kept on the phone and goes out by itself when atc
answers, even after the app closes or the phone restarts; a silent notification stands until then. Leaving the screen while you talk
sends what you said so far.

atc turns it into words with the same speech to text as WhatsApp voice notes (`ATC_STT_URL`; without one the assistant gets the
sound file) and passes them on as if you had written on WhatsApp, where the answer comes. Without WhatsApp the assistant answers
in its own conversation. What it is told about such a message is in the `left.` lines of `modes/lines.json`.

### Sharing what's on the screen

The assistant screen also shows a small thumbnail of the screen you held the key on. Tap it to send that screen, with the app's
name and the link when the app gives one, to the assistant, a running session or a new one, with
your words. The session is told it is a quick share from your phone and, when atc has WhatsApp, to answer there (the assistant's
answer comes there by itself). You land back in the app you were in, or on the atc page if it was atc's own. **Share to another app** opens Android's own share sheet with the
picture instead.

It needs one switch, **Use screen and app data**, under Settings → Apps → Default apps → Digital assistant app; the app's
checklist shows its state and opens it. Android turns it off again when the digital assistant app changes. The capture stays in
the phone's memory until you send it, and is dropped when you leave the screen or hold the key again. There is none from the lock
screen or from an app that blocks screenshots.

What the session is told is in `modes/screen.md` and the `screen.` lines of `modes/lines.json`; your own files in
`~/.config/atc/modes/` replace them.

### Put on your screen

When you ask to see something on a call, the assistant, or the agent your call is with, can put it straight on the phone's
screen with `atc open`: a page (`atc open @reports/summary#intro`), a session (`atc open @reports`), one of its shared-browser
tabs, live, so you can tap and type in it (`atc open browser`), or a link (`atc open https://…`). `atc show <file> --open` does it
for a file of its own. A link opens in the phone's browser, where you are logged in; the call goes on behind it, and back brings
you to atc. It opens through the phone's assistant role, so atc must be the digital
assistant; anything else falls back to a notification. No other session can use it, and an agent only while the call is with it.
