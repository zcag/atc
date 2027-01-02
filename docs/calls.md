# Calls

Calls are an add-on: `atc voice install [--lang en] [--also tr] [--engine pocket-en]` sets up the call stack (`voice/`, its README lists the settings) on this machine: Linux with systemd or macOS with launchd ([what differs on a Mac](#on-a-mac)), CPU only by default, about 2 GB on disk. `atc voice status` and `atc voice uninstall [--purge]` do what they say. No phone is needed: the atc app and the browser call it over atc.

On CPU a call works on 2 cores (first audio about 2.5 to 3.2 s after you stop, most of it Claude's first token; the voice breaks up on 1 core). Streaming speech recognition is the weakest part: it reads some words wrong, which the assistant then has to guess at.

Voice quality depends on the engine. The default, `pocket-en`, runs on CPU with preset voices you choose from in Settings, Persons, or with `--voice`, and can sound less natural. Turkish gets `pocket` and [Ahenk Cep](https://github.com/ozguradmin/ahenk-turkish-tts), also on CPU, which has one designed voice, not a real person's. Higgs, on a GPU with about 5 GB of memory, sounds much better, and clones a voice from a short clip and its transcript. It is set up by hand (`voice/README.md` lists its settings) and its licence is research and non-commercial, so check those terms before using it for work.

atc has no voice mode in a session: to talk, call the assistant. **Call about this** in a session's
menu or the palette tells it which session you mean. On the call, the assistant can hand the line to [an agent that
can talk](#talking-to-an-agent); on that agent's own session the same entry is **Call**, which goes straight to it.

They need three services next to [the hub](assistant.md), each with a row in Settings, all three set up by
`atc voice install`: the **call line**, which carries a call's audio; a **talker**, which holds the call (hears you,
knows when you are done, speaks the assistant's words); and a **voice engine**, which turns its words into speech. They
cost a GPU, or a CPU with slower replies, plus plan tokens. The voice engine also answers the **voice picker**
(`ATC_CALL_VOICES`), which lists voices, plays samples and keeps each language's pick. `atc voice install` sets both
addresses unless you already set them, and fetches the characters. `atc setup` offers all of it.

```sh
ATC_CALL_LINE=http://127.0.0.1:8807      # the call line, for atc call and the app
ATC_CALL_VOICES=http://127.0.0.1:8812    # the voice picker: the voice engine, or a service of your own with the same /api/voices
ATC_CALL_NUMBER=+15550100                # optional: the number atc call rings, defaults to the first ATC_WHATSAPP_OWNER
ATC_CALL_LINE_NUMBER=+15550101           # optional: the assistant's own number, shown in the phone's call log
```

## Changing the voice

Ask for another voice on a call ("something calmer, a woman") and the assistant looks some up, tells you about them and
switches; its next sentence is in the new voice. It runs `atc voice find` and `atc voice use`, which you can run too, on
the machine that runs the calls. Searching needs the `elevenlabs` engine ([settings](../voice/README.md#settings-configatcvoiceenv));
with any other, `atc voice use` picks among that engine's voices.

## Live faces

A character can be video of a person, drawn while they speak from the voice itself, by a service of yours on a GPU. atc ships
the plumbing, not a service. Set its address in Settings (`ATC_CALL_FACE`), `TALK_FACE=ws://<address>/voice` in `voice.env`, and
add a character: a folder in `personas/` with `persona.json` `{"kind": "live", "face": "<name at the service>", "files": ["poster.jpg"]}`
and a `poster.jpg` of them, listed in `index.json`. The service answers:

- **`/voice`**, which the talker connects to during a call. Text: `{"rate": 24000, "state": "listening"}` (and each change), and
  `{"cut": n}` when frames from number n on will not play after all. Binary: `[u32 n now][u32 n of this frame][20 ms of s16le]`,
  little endian, up to 2 s before the frame plays unless it asks for more; a message without sound is the clock, 50 a second. It may answer
  `{"hold_ms": N, "ahead_ms": M}`: how much of a reply it has to hear before the first sound, which delays the start of each
  reply by that, and how early it wants the rest (up to 5 s).
- **`/face?character=<name>`**, one connection per screen. Binary: `[u32 ms][u8 1 for a key frame][VP8]`, square pictures, ms on the clock
  where frame n starts at 20 n. Text is ignored.
- **`/status`**: `{"people": ["<name>"]}`.

The pictures have a connection of their own, and a screen shows each one when its speaker reaches that moment, so a slow
picture never holds up the voice.

## Your own voice server

The voice can come from a server of yours instead of an engine on this machine: a GPU box with Higgs or Kokoro, or a hosted
service. Nothing heavy is installed here, so it also gives an Intel Mac or a small machine a better voice.

```sh
atc voice install --tts-url http://gpu-box:8880 --voice af_heart
```

It takes anything with OpenAI's `POST /v1/audio/speech` that returns raw 16-bit PCM. With no `--voice` it uses the first in the
server's `/v1/audio/voices`. Its model, sample rate (24 kHz unless you say) and key are settings in `voice.env`
([the list](../voice/README.md#settings-configatcvoiceenv)). Text and speech go over that connection as they are, so use a
private network or HTTPS. There is no fallback: while the server is down, calls connect and stay silent, Settings says so,
and the voice is back when the server is. It adds the network and the server's own first-audio time to each reply.

## On a Mac

`atc voice install` runs the same stack as launchd agents of your user (`io.github.zcag.atc.delta-*`), rendered from the
same unit files, and `status` and `uninstall` work the same. No Xcode or Python of your own is needed, only
[uv](https://docs.astral.sh/uv/). What differs:

| | Apple Silicon | Intel |
|---|---|---|
| Default voice | `pocket-en`, as on Linux | `piper`: torch has no Intel Mac build, and `pocket-en` and `pocket` need it, so install refuses them and says so |
| Other engines | `pocket` (Turkish), `piper`, `kokoro`, [your own server](#your-own-voice-server) | `kokoro`, which needs a fast machine: at about real time under Rosetta on an M5 Max, with 5 s before its first audio; [your own server](#your-own-voice-server) |
| Turkish calls | Yes | The transcriber runs, but piper and kokoro only speak English here, so it takes your own server |
| Measured | M5 Max: the voice starts 1.9 to 2.5 s after you stop, with a stand-in for Claude that takes 0.8 s, so about 2 to 3.5 s with Claude's real first token. `pocket-en` takes 0.03 s to its first audio and renders 14 times faster than real time, on 2 threads or 4 | Only under Rosetta on that same M5 Max (1.4 to 2.2 s the same way), never on a real Intel Mac |

Smaller Apple Silicon chips have not been measured.

- **The Mac has to be awake.** A call holds off idle sleep (`caffeinate`), but closing the lid still sleeps a laptop and
  ends the call, and a sleeping Mac can't be called. Linux on a machine that stays on doesn't have this.
- **You have to be logged in.** launchd starts user agents at login, as it does for atc itself.
- **Logs** are `/tmp/delta-call.log`, `/tmp/delta-tts.log` and `/tmp/delta-talk-app.log`, gone after a reboot, not the journal.
- **A busy machine.** Linux gives the units their own `calls.slice`; a Mac has no such thing, so they run as launchd's
  `Interactive` process type, its highest. With all 18 cores of that M5 Max kept busy the voice started 0.4 s later and
  held up (37 ms dry in a 45 s call).
- **Higgs**, the GPU voice, has only been run on Linux, through audio.cpp's Vulkan build. A Mac can use one running on
  another machine, as [your own server](#your-own-voice-server).
- **A phone on USB** (`--phone`) needs `adb` (`brew install android-platform-tools`). It has not been tested on a Mac.
- `uninstall --purge` leaves uv's own cache in `~/.cache/uv`, as on Linux: `uv cache clean` removes it.

## Calling the user

```sh
atc call [--reason TEXT] [--wait] [--timeout 45s] [--app | --phone | --whatsapp]
```

rings the user with the assistant on the line, on the atc app first and on the SIM phone line when
the app does not ring within 8 s (no data, phone off, an old app). It only ever calls the user's own
number. When they pick up, the assistant is on the line: its first message carries the reason and,
from another session, that session's sender line, so it says why it called and passes their answer
back with `send`. The talker sends that first message while it still rings, so the hub marks it as
ringing and the opening is ready the moment they answer. Without `--wait` the command returns at once,
and a call nobody picks up comes back to the session that asked as a message saying so (the
assistant's own calls come back on the channel it was busy with). `--wait` prints the outcome instead:
`answered`, `no-answer` or `busy` (a call is already on). A call they decline in the app is not
retried on the phone line. `--app` and `--phone` pin one line; `--whatsapp` makes it a WhatsApp voice
call from the bot account instead.

## Calling someone else

```sh
atc dial NUMBER|NAME --reason TEXT [--name NAME] [--called NAME] [--brief TEXT|-] [--whatsapp]
atc dial ls
atc dial done NAME
```

has the phone line (the SIM, or WhatsApp with `--whatsapp`) call anyone, a guest or not, when the
user asks for it. The guests' conversation takes the call. What it is about goes to
`~/guests/NAME/call.md`: who asked, the reason and the brief (who they are, what to find out or tell
them). The talker puts that file in front of the first turn of every call with them, so the call out
and any call back, even after the conversation started over, know what it is about.

Someone who is not a guest goes on `~/.config/atc/callees` (`name number [called]`), which the line
reads like the guest list: their number may be dialed and is answered, for one conversation. When a
call with them ends properly, the guests' conversation tells whoever asked how it went and runs
`atc dial done NAME`: their number rings out again and the brief moves to `~/guests/NAME/calls/`. A
call not picked up, cut off or dropped stays open, so their call back reaches it. A guest dialed
stays a guest; `done` only files the brief. They get none of the guests' WhatsApp access.

## Talking to an agent

The assistant answers every call. An agent with `"talk": true` in its `agent.json` can take the line from it, in
that same call, and hand it back.

- **Moving the line.** Say so ("put Focus on"): the assistant connects you when it finishes speaking. In the app or
  the page, tap the name on the call screen (or the strip of names, or ⋯ Talk to). **Call**, in the More menu and
  the palette on the agent's session and as a button in Agent details, starts a call that opens on it, or moves the
  live call to it. "Back to the assistant", or the assistant's own name (`TALK_ASSISTANT`), works on any line, also while the agent is
  in the middle of a long tool, because the talker hears it, not the agent. On a phone line with no screen, the
  words are all there is.
- **Knowing who you hear.** Two notes on every move (rising to an agent, falling back), then the one you moved to
  speaks first, knowing what was just said. With `"person": "<id>"` in its `agent.json` it has that person's voices
  and avatar. The app shows its name. With `"language": "en"` the call switches to that language while you are on
  its line, and with it to whoever the assistant is in that language when the agent has no person of its own; leaving
  brings back the language you were in. A stop word in the language you came from still stops it. The line moves (and a call hangs up) once the words before the reply's tag are said; whatever the agent still does in that turn goes on without you. An app that loses its connection during a move is told who is on the line when it
  is back.
- **Busy or asleep.** An agent in the middle of a turn, or waiting on a permission prompt, can't take the line: it
  stays where it is, and the one you are talking to says so and offers to pass a message. One that is stopped or
  has no conversation yet starts in a few seconds.
- **No answer.** An agent with no Claude running 8 s after the move (`--line-wait-ms`), one that says or does
  nothing for 30 s (`--line-think-ms`), or one that fails, loses the line: the assistant says at once that it isn't answering and
  carries on from what you last said. `line-silent` in `turns.jsonl` says why. An agent reads its whole conversation again when it moves to
  the line, so a long one takes a while to say its first word; after 6 s (`--line-hold-ms`) you hear that it is still on it.
- **What you miss.** While you talk to an agent, reports still reach the assistant, who is told you are elsewhere,
  and the next time you are back it tells you what you need to hear. `atc call` from anything rings on the line
  instead (outcome `knocked`): two notes and one sentence in the assistant's voice at the next pause.
- **What it may do.** Nobody can approve a tool on a call, so it follows [the assistant's level](presets-and-agents.md#on-a-call)
  with its own folder, and a deny in its `settings.json` still wins. When a tool is refused it tells you, and can start a session for that work.
- **What it costs the agent.** Nothing lasting. While on the line its conversation runs in the hub as a stream-json
  process on its own session, so its words stream to the voice; messages to it (`atc send`, wake-ups) go through the
  hub, and its reply to those isn't spoken. The way it talks comes from one talk-mode message at the start of the
  line (`modes/line.md`, with the rules every call shares, how short to be included, from `modes/spoken.md`), and the end-of-call message returns it to writing; those and the short spoken turns are
  all that stay in its transcript. When the call ends and its last turn is done, it goes back to the background.

Moving away from an agent doesn't cut its work: its turn runs on, and it stays open until the call ends, so coming
back is instant. Agents run on the machine with the call line, for now.

## Calls in the app

**Call about this**, in a session's More menu and the palette (**Call** instead on an agent that can talk, see
[Talking to an agent](#talking-to-an-agent)), starts a call (or returns to the live one) and tells the assistant
which session you mean: `POST /api/call/about` keeps a one-time note that
the feed puts in front of the assistant's next turn, dropped after five minutes if no turn comes. It
hears you through `modes/phone.md` and passes your words on with `send`; it cannot answer a session's
permission prompt, so those are still a tap.

The app makes and takes calls like WhatsApp does: a self-managed Telecom call (Android 14's own
transactional API, `Telecom.kt`; Android 14 or newer), so the phone's call log and recents list them
(`EXTRA_LOG_SELF_MANAGED_CALLS`) under the assistant's own line, `ATC_CALL_LINE_NUMBER` in atc's env
(so calling back from recents reaches the assistant over the SIM), with an "Assistant" contact the app
adds once if no contact has that number; a missed call gets the app's own notification, so Android
shows its own call notification and lock-screen ring, Bluetooth and car buttons answer and hang up, a
SIM call can put it on hold, and audio routes between earpiece, speaker and headsets. You call from
the menu (Call the assistant), the Assistant screen or the launcher icon's Call assistant shortcut.

```
phone app ── wss://<atc>/api/call/line (atc's login) ── atc ── ws://127.0.0.1:8807/app ── call line
                                                                                  │ same events as the SIM line
                                                                              talker ── hub
```

- **Audio** is mono s16le in 20 ms binary websocket frames: your voice at 16 kHz (what the speech
  recognition takes), the assistant's at 24 kHz, the voice model's own rate (the SIM line gets 16 kHz).
  The app asks for it with `out_rate`, so an older app still gets 16 kHz. The talker treats an app call
  like any other (`via: app`). The phone records with `VOICE_COMMUNICATION` (Android's echo cancelling)
  and plays after a jitter buffer. Its counters (played, underruns, dropped, buffer depth, the audio
  route and whether echo cancelling is on) reach the call line every 10 s and land in the call's line in
  its log: read them before reaching for Opus or UDP. On speaker or in a car the assistant's voice can
  come back through your mic; the talker drops a turn mostly made of its own words from the last seconds
  (app calls only).
- **The call screen follows the call.** The character is on screen from the ring on, or while you are calling. The talker sends `persona` events over the line (listening,
  hearing with your words as they are recognised, thinking, the tool it uses, speaking with the
  sentence) and the screen shows them as a live transcript and a persona. Words said on after a pause
  come as the whole sentence again with `again`, and take the place of the first ones; a transcript opened later does the same. Tapping the persona while
  it speaks or thinks stops it (`interrupt`). Push to talk (the PTT button on the call, `t` in a browser; each device remembers
  it) keeps the microphone closed unless the talk button is held (or space, in a browser). Pressing stops what the voice is saying
  (`talk-down`), a pause while holding does not end the turn, and letting go sends it at once (`talk-up`).
  With it on, the app does not turn the screen off at your ear, since you need the button. A persona (`Persona.kt`) gets those states and reads
  both voices' loudness on the phone every frame it draws, so it moves with the sound and not with
  the network; the first one is an orb drawn by a shader.
- **Persons** start as June, Arthur and Tom (`voice/persons.json`), saved on the server's first start, so deleting them stays
  deleted. They bundle what a call shows and speaks with: a name, a character, a background and a voice per
  language, kept on the server in `persons.json` (`GET /api/call/persons`) with which one the assistant is in each
  language. Settings, Persons shows them as portraits: who the assistant is per language, everyone, and which person and background each
  talking agent has (it writes `person` and `background` in that agent's `agent.json`; with no person an agent keeps the assistant's, and a background of its own still applies). Person on the call swaps who the assistant is. The talker sends the call's
  language with every `persona` event, so when the language changes the call screen swaps character, background and
  name while the voice changes with it. In the app the name changes with the face, on the new character's first frame, or to the orb after 6 seconds if that frame hasn't come. A pick tells the voice service, so the phone line speaks with it too.
  With nobody picked for a language, the character kept on that device shows, and the voice service's voice speaks. A
  person holds nothing about how the assistant behaves, and nothing in it is tied to the assistant, so an agent can name one too.
- **Rooms** are in `$ATC_APP_DIR/personas/_rooms/`: a picture, best at a character's 768x1344, and optionally its light, glows, particles and moods in a `.json` of the same name ([the format](https://github.com/zcag/cel/blob/master/docs/how-it-works.md#rooms)). A person's editor adds and removes pictures. One replaces a `rig`
  character's own room. A picture with no settings gets a look from its pixels: a lamp-lit one is darkened like that room, a bright one (by its mean brightness) stays bright. The orb and the other kinds draw their own surroundings.
- **View** is how a device shows the call, kept on that device: **Character** (whoever is on the line, as above), or
  **Line** or **Bars**, built-in marks that only move with the voices, for a call in public. It leaves the person alone:
  the voice and name stay, and going back to Character shows whoever is on the line by then. On the call screen it is
  the switch on the frame in a browser and in the menu in the app; holding the frame goes to the next view.
- **Characters** are folders under `$ATC_APP_DIR/personas/<name>/` on the server (`persona.json` with
  `kind` and `files`, plus the files), listed in `personas/index.json` (`{"default", "personas":
  [{"name", "rev"}]}`); the phone downloads one when picked and keeps it until its `rev` changes.
  atc's binary carries none besides the orb; `atc setup`, `atc voice install` and `atc app characters` fetch the characters and rooms of the latest release without the app, and `atc app update` brings both up to date (`make personas`). The kept one starts from the phone with no wait on the server, on the
  dark backdrop until its first frame; the orb shows only when it is the choice, or when the character
  is missing or stuck for 6 s. Kinds: `rig` (drawings swapped like cel animation, `web/rig.js`,
  built with [cel](https://github.com/zcag/cel)), `illustration` and `footage` (`web/persona.js`, in the
  app through a WebView), and `head3d` (`Head3D.kt`, a glTF head with ARKit morph targets drawn by
  Filament and driven by `Animator.kt`: `nodes` names its head and eye bones, `axes` which local axis of
  each turns which way, `rest` a starting pose (arms down from a T-pose), `camera` and `focal` the
  framing). Ship a `head3d` model uncompressed: Filament can't normalize the skinning weights that
  quantizing (and so meshopt) writes, and the body disappears.
- **Android Auto** sees atc as a calling app (`CarCalls.kt`, category `CALLING`, Car App library):
  a Call button on the car screen, and Android Auto's own in-call view for every app call.
  Android Auto lists a car app like this one only when its install record names Google Play as
  the installer: its unknown-sources setting covers media apps, not car apps, and a VoIP app's
  calls reach its call view only when the app is on Google's list or is a listed calling app.
  The updater hands each update to Android's installer naming Play, so an install made that way
  keeps the mark (check with `dumpsys package io.github.zcag.atc | grep installerPackageName`).
  An install from `adb install` loses it. Plain Bluetooth in the car works through Telecom either way.
- **You calling:** the app sends `call`; the talker answers at once and greets.
- **A call to you:** the hub dials `via: app`, which the call line keeps quiet, and emits a `ring`
  event; atc pushes `{"ring": {"reason", "at"}}` through UnifiedPush. The app takes rings younger than
  60 s, opens the line and sends `ringing`; only then does the call line announce the call, so the
  talker starts the opening. Answering sends `accept`.
- **It rings in the browser too.** atc also sends the ring to every open page (a `ring` event on
  `/api/events`), and a page outside the app rings it beside the phone: it opens the line with
  `ring-here`, plays a ring and shows Answer and Decline (`A` and `E`). A page you used in the last
  90 s says `here`, which counts as the call reaching you like the app's `ringing`: the hub stops
  waiting to fall back and it rings there until the call's deadline. Any other page rings without
  counting, so with the app unreachable the hub still falls back to the SIM line after 8 s and the page
  stops ringing. Whichever device sends `accept` first has the call; the others are told
  it was answered on another device. Decline on any of them declines it; closing the tab only stops
  that page ringing.
- **One device per call.** A call belongs to the connection that placed or took it; another device
  is told busy (call) or gone (ringing, resume) and can't take it over.
- **Testing:** calls from the addresses in `ATC_CALL_TEST_FROM` (a machine running an emulator, say)
  go to `ATC_CALL_TEST_LINE`, a separate call line with a fake talker on it, so a test never touches
  the live line.
- **In a browser** (no app), the same menu item and Assistant choice open `#/call`, a web call on the
  same line (`web/call.js`, its audio worklets in `web/call-worklet.js`): the microphone with the
  browser's echo cancelling, resampled to 16 kHz frames, and the assistant's 24 kHz frames through
  the same jitter buffer as the app, the orb ported to WebGL, and the same `stats` with `"client":
  "web"`. Playback goes through a MediaStream into an `<audio>` element, which every engine's echo
  canceller hears (Chromium 155 on Linux cancels plain Web Audio as well, measured on a loopback
  sink). It places calls and takes rings (above), and it lasts as long as the tab: closing it hangs
  up. `/api/me` says `call: true` when atc has a call line.
- **A dropped line** (the phone changed networks) reconnects with `resume` within 8 s; after
  that the call ends.
- `internal/server/callline.go` is atc's side, `android/.../Call.kt` the call itself and
  `CallScreen.kt` its screen, notification and service.
