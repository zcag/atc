# voice: calls with the assistant

The runtime of `atc voice`, the add-on that lets the atc app (and optionally a phone on USB) call the assistant.
`atc voice install` carries these files in its binary and writes them to `~/.local/share/atc/voice`.

```
atc app ── atc (/api/call/line) ── call.py :8807 ── talk.py ── atc hub :8820 (the assistant)
                                   phone on USB ┘      │ VAD, turn end, streaming STT, barge-in
                                                    ttsd.py :8812 (TTS)
```

| file | what |
|---|---|
| `call.py` | the call line: app calls, and with `DELTA_CALL_BRIDGE=1` a phone over adb (`device/`, SIM and WhatsApp) |
| `talk.py` | the conversation on a call, one per line (`--line app`, `--line device`) |
| `ttsd.py` | streaming TTS over HTTP; `--engine` names one or more engines |
| `face.py` | sends the call's voice to a face service, early and numbered |
| `langpack.py`, `lang/<code>.json` | every word in a language (below) |
| `fetch.py` | downloads models and the TTS venv for the configured languages and engines; safe to rerun |
| `deploy.sh` | fetch, install the units, restart each only between calls; on macOS through `atc voice unit`, which is launchd's side |
| `systemd/` | the user units; generic, every value of a setup comes from `~/.config/atc/voice.env`. On macOS atc renders them into launchd plists (`unitCommand` in `voice.go`), so they are the only definition there too |
| `hub/cli.py` | type into the hub from a shell, for testing |
| `test/` | the pack test, `make check` runs it |

## Settings: `~/.config/atc/voice.env`

| setting | default | |
|---|---|---|
| `TALK_LANG`, `TALK_ALSO` | `en`, none | the languages this talker has, models and all: `TALK_LANG` and others (space separated) a call can switch to with `[LANG:xx]`. Calls start in Settings' Language when it is one of these (read at each call, no restart), else in `TALK_LANG` |
| `TALK_ASSISTANT`, `TALK_USER` | Settings' names (read at each call), then the pack's neutral names | the names in its lines |
| `TALK_TTS_ENGINE`, `TALK_TTS_VOICE`, `..._<CODE>` | ttsd's first engine, its default voice | per language, for example `TALK_TTS_VOICE_EN` |
| `TALK_ANSWER` | empty | numbers answered on the device line as the user; the app line always is |
| `TALK_STT` | empty | a Whisper endpoint for the second reading of short turns; empty skips that reading. A server shared with long jobs needs a lane for the call: anything in the URL's query goes along, so `...?live=1` works where the server knows it |
| `TALK_ARGS`, `TTS_ARGS` | empty | extra flags for `talk.py`, `ttsd.py` |
| `TTS_ENGINES`, `TTS_PORT`, `TTS_VENV`, `TTS_HF_HOME` | each language's default (`pocket-en`, `pocket,ahenk` for Turkish), `8812`, under the data dir, `~/.cache/atc/voice/hf` | ttsd; atc's voice picker (`ATC_CALL_VOICES`) is on the same port |
| `TTS_REMOTE_URL`, `TTS_REMOTE_MODEL`, `TTS_REMOTE_VOICE`, `TTS_REMOTE_RATE`, `TTS_REMOTE_KEY` | none, `tts-1`, the server's first, `24000`, none | the `remote` engine, your own server (`--tts-url`). The rate has to be what the server sends: raw PCM doesn't say, and a wrong one plays at the wrong pitch. Keep this file private if it holds a key |
| `ATC_VOICE_DIR` | `~/.local/share/atc/voice` | where the files run from |
| `ATC_VOICE_UNITS` | `delta-call delta-tts delta-talk-app` | what deploy.sh installs and restarts; add `delta-talk` for a phone, `delta-higgs` for Higgs |
| `TTS_ELEVEN_KEY_FILE` or `TTS_ELEVEN_KEY`, `TTS_ELEVEN_MODEL`, `TTS_ELEVEN_VOICES`, `TTS_ELEVEN_WAIT`, `TTS_FALLBACK` | none, `eleven_flash_v2_5`, none, `1.5`, none | the `elevenlabs` engine: its key, the model, names for some of its voices (`name=voice_id ...`; any other speaks by its id), how many seconds its first audio may take, and the engine that speaks when it can't |
| `TALK_MODELS`, `HF_HOME` | `~/.cache/atc/voice`, its `hf` | models and the rendered-phrase cache |
| `TALK_STATE` | `~/.local/state/atc/voice` | `calls/<talk-time>/`, `calls.jsonl`, `voice.json` (the voice per language), `eleven.json` (what an ElevenLabs voice was picked with) |
| `DELTA_CALL_BRIDGE`, `DELTA_CALL_PORT`, `DELTA_CALL_HOST`, `DELTA_CALL_DIAL_ALLOW`, `ANDROID_SERIAL` | `0`, `8807`, `127.0.0.1` (empty is every interface), none, adb's pick | the line |
| `HIGGS_DIR`, `HIGGS_VOICES`, `HIGGS_URL` | under the data dir, `:8841` | Higgs, on a GPU, set up by hand |
| `TALK_FACE` | empty | a face service's `/voice` (`ws://host:port/voice`), which draws live characters from the voice ([docs](../docs/calls.md#live-faces)) |
| `TALK_PICKER`, `PICKER_DIR` | empty, `~/.local/share/atc/voice/picker` | the picker (below): `http://127.0.0.1:8842` turns it on, add `delta-picker` to the units; empty is the rules without it |

## Another voice, during a call

`atc voice find WORDS` searches ElevenLabs, the account's own voices and then the public library, and shows each one's
labels, description and how much it is used. `atc voice use ID` speaks with one from the next sentence, also in the middle
of a reply, on every line. It says one word with the voice first (1 or 2 credits): that adds a library voice to the
account, which takes 7 to 8 s the first time and no voice slot, and a voice that can't speak is refused with ElevenLabs'
reason while the old one stays. The key needs Text to Speech, and Voices: Read to search. `--with` keeps request fields for
that voice (`{"model_id": ..., "voice_settings": {...}}`). The spoken phrases (greetings, fillers) are rendered in a new
voice once it has stayed for a minute, about 1,000 characters per language, and kept on disk; until then the ones
that aren't there are left out. When ElevenLabs fails, `TTS_FALLBACK` speaks in the language's voice from `voice.env`.

## Built-in voices

`persons.json` holds the people a new install starts with and what each one's voice is on each engine. To change a voice,
change its line in `voices`:

```json
"june": {"pocket-en": "june.safetensors", "pocket": "june.wav", "kokoro": "af_heart"},
```

A value is the engine's own voice name, or a file in `voices/` beside it, which `atc voice install` writes with the rest
of the stack. A voice can choose its engine: June lists `ahenk` and not `pocket`, so she speaks Turkish on Ahenk Cep even
though the language's engine is `pocket`. With no entry for any engine that is loaded and speaks the language, it is the
default voice of the language's engine. pocket-en takes a voice exported to `.safetensors` on any
machine, and a recording only where Kyutai's gated weights are available, so ship the export (without those weights a
recording falls back to `alba`, with a line in the log). pocket takes a recording. A file in `voices/` is compiled into the
binary, so keep it small.

## macOS

`docs/calls.md`, "On a Mac", says what a user gets. For working on it: the labels are `io.github.zcag.atc.<unit>` in the
user's launchd domain, which is per user and not per `HOME`, so a test in a scratch `HOME` has real labels (its plists
spell out that `HOME`). Logs are `/tmp/<unit>.log`. `UV_PYTHON=3.12` is set there because uv otherwise takes the newest Python
it finds, which can be newer than onnxruntime's wheels. On Linux it isn't, to leave a working setup's environments alone.

## Adding a language

Copy `lang/en.json` to `lang/<code>.json`, translate it and point `STT` at a streaming sherpa-onnx transducer (`hf`
for a Hugging Face repo, or `base` and `dir` for files at a URL); `test/test_lang.py` checks the keys and slots match.
Everything heard and said follows the call's language: its word lists (`BACKCHANNEL`, `STOP`, ...), `STT`,
voice, markers and spoken lines. Any language's hangup tag ends a call, whichever language it is in, as soon as the goodbye before it has been said: a reply that goes on with tool calls after it hangs up there and the turn keeps running in the hub, without the call. After the goodbye `--bye-wait-ms` leaves room for theirs, except when their own turn asked for the hang-up (`HANG_UP_ASK`); asking again during that wait («Yine kapatamadın») ends the call rather than keeping it.
`GARBLES_OTHERS` says this language's transcriber turns the call's other languages into noise (English's does, Turkish's spells
English well enough): then a turn also carries another transcriber's reading when the two disagree, so the assistant can
tell the user switched. The built-in modes
(`modes/phone.md`, `guest-call.md`) quote the English `CUT_OFF` and `[HANGUP]`; a language with other markers needs its
own copies of them in `~/.config/atc/modes`.

## Cutting in

Speech over the voice pauses it after `--barge` ms, and stops it at a stop word, three words of theirs or two seconds. On
the app line a word is needed first, or `--barge-alone` ms of voice, because a phone on speaker or in a car can play the
voice back into its own microphone. A call counts as clean until that happens: once what was heard over the voice was
twice its own last few seconds of words, in order (`leaks` in `turns.jsonl`), or its loudness follows the voice's
(`echo`), only a word that isn't in what it said the last minute pauses it. Voice alone has to do on a clean line: the English transcriber writes a word about a
second after it is said.

## Reading a turn twice

With `TALK_STT` set, a short turn is also read by Whisper, because the streaming transcriber has no context for a lone word.
`--second-all <language>` (in `TALK_ARGS`) does the same for every longer turn in that language, with `TALK_STT_WORDS` as
Whisper's prompt: the terms you use that it would otherwise misspell, a short list. The assistant gets the second reading as
a note beside your words when the two differ, and your words on screen stay the streaming ones. A reading later than 0.8 s,
or one that `WHISPER_JUNK` catches, is left out. `second` lines in `turns.jsonl` carry both readings and how long Whisper took.

## The picker

`picker.py` lets a small local model choose what delta says around the assistant's reply, from the pack's `PICK_*`
lines. `delta-picker` serves it: llama.cpp's `llama-server` (Vulkan build) in `$PICKER_DIR/bin` and the model as
`$PICKER_DIR/model.gguf`, set up by hand like Higgs. Gemma 4 E4B (Q4_K_M) takes about 5 GB beside Higgs on a 16 GB GPU,
which slows a Higgs render by 1% loaded and 3% at four picks a second.

- **Fillers** say nothing: the model only picks the kind of sound for the turn (looking, thinking, waiting on a request,
  listening, a complaint) or none for a bare yes, asked when the turn is sent so the answer is in by `--ack-ms`.
- **Greetings** by the clock and how long ago the last call ended (not for guests).
- **Tool lines** say what a tool call is doing, and only what its input says (the hub's `tool_input` event, sent once
  enough of the input has streamed: whom an atc tool is for, a command's `description`). atc's own tools take a fixed
  line from the pack's `TOOL_LINES` with the target's title, which the hub looks up (`title`) and `spoken_title` cuts
  short; a target it can't place is not named, and no input in time is no line. The rest are written by the model, 2 to 5
  words, for Bash from the assistant's own description alone. Without either the pack's `PROGRESS` line plays, which claims
  no more than the tool's name does. The model must never be asked with less: given just `mcp__atc__send` it copied its
  prompt's first example, so sends to anyone were announced as going to one session. Only housekeeping (tool lookups, todo
  lists) gets no line. A written line
  may follow a filler, and the filler waits while one is coming. **On trial since 2026-11-08:** atc's read tools
  (`mcp__atc__read`, `state`, `sessions`...) get a line too. That reverses the user's decision of 2026-11-01 to keep
  them quiet (the one fixed «Session'lara erişiyorum.» on nearly every turn was the most repeated line); the written
  lines vary and name what is read, so he kept it to listen to and may turn it back off: put those tools back in
  `QUIET_TOOLS` in `picker.py`.
- **Hold lines** come from `PICK_HOLDS` by what the open tool waits on, with no model.
- **The opening of a call delta makes** to the user, when the hub passed a reason: written from it (about 0.3-0.5 s)
  and voiced while it rings, so it is ready at pickup instead of waiting for the assistant's (one call: 5.6 s to the
  first word). The assistant isn't asked for an opening; the user's first reply reaches it with `OPENED`, what was
  said. An opening that isn't voiced in time, or fails its check (his name missing, code, too long), gives the
  assistant's opening as before. Guests always get the assistant's. Whichever it is, `CALLOUT_HELLO` («Alo?») plays at
  release when nothing is ready yet.

How every written line should sound is the pack's `PICK_STYLE`, in that language: for Turkish, everyday spoken Turkish
in its own words rather than a word-for-word rendering of the English it is written from, with the English terms Turkish
speakers use left as they are.

The wording within a kind is chosen in `Wording`: a line never comes twice running, and the weight beside it is a habit.
Only lines already rendered are offered, so a take that failed never plays.

It only advises. Each choice has a deadline (`--picker-ms`, `--picker-greet-ms`, `--picker-tool-ms`); a late answer, an
error, a line that fails its check (too long, code, a repeat) or a bug in `picker.py` gives `FALLBACK`, and that moment
goes to the rules without it. A server that is down at the start of a call, or two misses in a row, turn it off for the
call. `pick`, `picker` (misses) and `progress` lines in `turns.jsonl` show each choice and its time.
`test/test_picker.py` runs it against a fake server that is down, slow, broken or talking nonsense.

## Testing without a phone

`talk.py --sim caller.wav --hub http://127.0.0.1:<port> --lang en --end-ms 700` plays a WAV as the caller through the
whole pipeline and leaves `call.wav`, `turns.jsonl` and `debug.jsonl` in its `--out`. `DELTA_CALL_BRIDGE=0
DELTA_CALL_PORT=8817 call.py` is a line with no phone; `ATC_CALL_TEST_LINE` sends test app calls to it.

## Is the phone line listening?

`/status` has `"bridge": "up"` only while the phone answers `call.py`'s pings (every 2 s) and its listener agrees with the
call state Android itself reports. Otherwise it is `deaf` (a dial is refused) or `down`, and recovers by itself: each pong
carries the whole call state, so an event that got lost is made up from the next one (`bridge: missed` in the journal), a
listener that missed a change is registered again (`deaf: the call is ...`), and a bridge that stops answering is started
again unless a call's audio still flows. The bridge sends its events to whoever sent the last command, so something that only opens
the port can't take them; it is logged as `control: a client left without a command`.

`test/test_deaf.py` covers `call.py`'s half (`make check`). `test/bridge_on_phone.py SERIAL` runs a second bridge on the phone,
beside the live one and without a call; run it after any change to `CallBridge.java`.
