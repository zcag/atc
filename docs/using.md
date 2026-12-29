# Using atc

## In a browser

`atc serve` prints a link with a login token. Open it once and the browser stays logged in.
`atc token` prints the token again.

- Sessions are grouped by what they need: **needs you** (waiting for a permission or an answer),
  **your turn** (finished, waiting for your next message), **working**, and **stopped**.
- Open one to get its terminal. Close the tab whenever you like; the session keeps going.
- **On a phone** (under 740px wide; an iPad in portrait already gets the wide layout) the same pieces show one at a time. Home is the session list,
  with a search box and a chip per bay, and a question or a permission request can be answered from
  its row. A session has one header (back, which shows a dot while another session needs you, and
  the ••• menu) and tabs for **Chat**, **Terminal**, **Page** and **State**; the bar at the bottom
  (Sessions, Pages, Assistant, Search) comes back when you go back to the list.
- **On a foldable** the closed phone is the phone layout, and the open one has two more, which small tablets and a phone on its
  side get too. A rail on the left edge replaces the top and bottom bars in both. *Held wide*: the list is the left page and the
  session the right one, meeting at the hinge; opening a page or the terminal gives it the space of the list (the arrow, or Chat,
  brings the list back), and with nothing open the right page shows the assistant's last words, new pages and what the agents
  hold. *Held tall*: your sessions are tabs along the top, and a page sits above its conversation; drag the bar between them,
  double tap it to put it back at the hinge. Folding keeps your draft and the line you were reading. **Next** in a session's header
  goes to the next one waiting on you.
- **The session before this one** is one move away: `alt s` from anywhere, `s` in a session, a tap on **Session** when it is
  already on, or a finger across the session's header. The same again brings you back.
- **Back** on an Android phone closes what is open over the page first: a menu, New session, a file, the palette.
- **Transcript** is the conversation as something to read, and it opens at the end: your last
  prompt at the top, Claude's reply below it, and the turns you have already read folded into one
  line each above (the ones that arrived since you last looked stay open). It covers the whole
  session however long it is: atc keeps an index of every turn and loads a turn only when you open
  it. What Claude did between your prompt and its reply reads as a short story told in its own
  words, one line per part of the work, with what came out of it as badges: tests passed or
  failed, commits, pushes, deploys, pages it showed you. Open it for each step: commands with their
  output, edits as diffs, screenshots it looked at, pages it searched, agents it started (as their
  own thread), and the questions it asked you with the answer you picked; reading and searching
  steps fold into one "Looked at" line. While a session works, its latest steps stay open with a
  timer on the running one.
  - **Outline**, **Story** and **Everything** (`l`) choose how much to show; Settings, Reading sets
    the typeface, size and line length.
  - **Zen** (`z`, or the ••• menu on the phone) leaves only the words: your prompts and its replies, without
    the steps, the panes or the box. It keeps your place in the text. `z`, `esc`, the back button or
    Leave zen ends it, and Enter ends it and goes to the box. **Aa** (`a`) sets the size (also `-` and
    `=`), typeface, line length, line spacing and colours: the theme, or warm Paper, Sepia, Dusk or
    Night, which apply only in zen. They are kept per device.
  - **Zen on a page**: with a page open, **Zen** on its bar (More on the phone), or `z` while you are in
    the page, leaves only the page. With the transcript beside it, `z` follows where you last clicked:
    in the page it maximizes the page, anywhere else it is the transcript's zen. `z`, `esc`, the back
    button or Leave zen brings everything back as it was.
  - **Find** (`f`) searches the whole session (prompts, replies, commands, file names) and filters
    to the turns with failures, commits, changed files, deploys or questions.
  - **What this session produced** lists the files it changed (open one for all its edits as one
    diff), its commits, pushes, deploys, the pages it showed you and running servers.
  - The box at the bottom (Enter) writes to the session: Enter sends, Shift+Enter is a new line, and
    a draft is kept per session. Attach files with the clip, by pasting or by dropping them. A
    message shows in the transcript the moment you send it, and stays there with "Try again" if it
    could not be sent. Above the box, the summary's suggested replies send with one tap.
  - Select any text for **Quote**, **Explain**, **Push back** or **Do this** (each quotes it into
    the box with a start you can edit), **Copy** or **Find**.
- **New session** starts Claude in any folder, with an optional name and first message. Paste, drop
  or attach images and files in the prompt; they upload to the session's machine when it starts. A folder
  Claude Code doesn't trust yet gets trusted on the way ([Install](install.md#notes)).
- **Assistant** (the chat button, or `a`) opens one session with the atc tools, for asking about
  your other sessions or driving them. It is the same session the phone's side key opens, and with
  a hub (see [The assistant](assistant.md)) the same conversation as WhatsApp and calls.
- **Earlier** lists past conversations, folded until you open it. Open one and press **Resume** to continue it.
- On a phone, a row of keys above the keyboard gives you Esc, Tab, Shift+Tab, Ctrl and arrows.
  Drag on the terminal to scroll.
- Press `?` for keyboard shortcuts.

When two screens show the same session, the one you last typed in decides the terminal size, and
the other scales to fit. **Fit to this one** takes it back.

## Dictation

Every prompt box (a session's, New session's, the backlog's, Share's) has a microphone. Tap it and talk: your words appear in
the box at the cursor while you speak, and the wave turns from green to ink as each stretch of your voice becomes text.

- **Send** (Enter) stops, waits for the last words and sends. The lit microphone (Esc, or a tap on the text) stops and leaves the words in
  the box to edit. The cross throws away what you said and puts back what was there.
- A tap on the microphone, or `alt v`, keeps it on until you do the same again. **Hold** either to talk only while you hold it.
- **Point while you talk**: select something in the conversation and tap **Point at this**. It lands in your prompt where you were
  in the sentence, a few words inline and more as a quote.
- **Say "scratch that"** as a sentence of its own to take back the one before it, and **"send it"**, after a short pause
  and followed by two seconds of quiet, to send.
- **Tidy** appears over a dictated text: it takes out the ums, false starts and repeats and keeps what you asked for. **As I said
  it** puts your exact words back. It needs a small model (`ATC_SPEECH_LLM_URL`).
- Names from the session (its files and the terms in its replies) go along as a hint, so they are spelled right.
- Nothing you said is lost when the server can't be reached: atc keeps the sound and tries again, and offers **Try again** if it
  still can't. A minute of silence closes the microphone.
- It needs a speech to text server (`ATC_STT_URL`, any with OpenAI's `/v1/audio/transcriptions`, such as a local Whisper) and
  atc's HTTPS address, since browsers give a page the microphone only over HTTPS. The sound goes to that server and atc does not
  keep it.
- It listens for English. Another language is one setting, **Dictation language** (`ATC_DICTATE_LANGUAGE`, a code like `de`);
  `auto` detects it each time, which is slower.
- Taps, scrolling and other noise are not sent: it only listens to a voice, so whispering may not register.

## Wisp links

With `ATC_WISP` set to the address of Wisp, a self-hosted inbox, a
link to one of its conversations, messages or drafts in a session's transcript gets that item drawn
under the message, one line you open in place. The link stays as it was. `ATC_WISP_HOSTS` lists
other addresses its links use. Wisp has to let atc's address frame it. When Wisp can't be reached,
the links stay plain links.

## Shells

A **Shell** is a plain login shell on one of your machines, with no Claude in it: the way in when
Claude is out of quota, broken or not running. Open one with **Shell** at the top of the New session window, or
**New shell** in the palette (`/` or Ctrl+K), on any machine and in any folder (your home folder
unless you pick one). Each shell lives in a tmux server of atc's own (`~/.config/atc/shells.sock`,
apart from your own tmux), so closing the tab, losing the network or restarting atc leaves it
running: open it again from **Shells** in the list. **Close** ends it, as does `exit`. The mouse
wheel (or a drag on a phone) scrolls back through its output. Shells need tmux on that machine
(Settings, Shell); they are behind the same login as everything else in atc.

To run one command and be done, type `$` and the command in the palette (`$ df -h`): it runs in
the folder of the session or shell you have open (else your home folder), on that machine, as
your login shell would run it (aliases and functions work). When it finishes it shows its exit
status and closes on the next key, taking you back to where you were. The **Command** field of
**New shell** does the same with a folder and machine you pick. **Close** on a shell sitting at
its prompt closes it without asking.

## From a terminal

```sh
atc login https://atc.example.internal <token>   # once, on each computer
atc pair                                         # on a logged-in machine: a QR code and text for a new device
atc login <pairing text>                         # on the new one: it gets a token of its own
atc                                              # the session list, live
atc ls                                           # the same, printed
atc attach 2                                     # open a session (row number, id or part of the title)
atc new ~/code/app "fix the failing test"        # start one
atc history "auth bug"                           # search past conversations
atc resume "auth bug"                            # continue one
atc stop 2 · atc rm 2 · atc rename 2 "name" · atc pin 2
atc summary 2                                    # its final message in short
atc outputs 2                                    # what it produced, with links to open its files
atc state 2 inbox                                # a page's state as JSON; --set merges stdin into it
atc usage                                        # plan limits and tokens per day
atc usage 2                                      # one session's tokens, turns and estimated cost
atc limits --short                               # session 4% · week 73% · resets 3h 05m
atc top                                          # memory, CPU, disk per session, and what outlived its session
atc top api                                      # one session's processes
```

Commands that print something take `--json`. `atc limits --short` is one line, for a status line or
a shell prompt. `atc help` lists every command.

The terminal UI groups sessions as the web list does, two lines a row, with the machine when there
are several. The footer shows five keys and your plan limits (checked every two minutes); `?` lists
every key. `o` shows the highlighted session's outputs, `u` its tokens and estimated cost, and `U`
the plan limits with tokens per day.

`atc new` without a folder uses the current one, written relative to your home folder, so the
same path works on a server where your projects live under the same names.

Inside an attached session, Ctrl+Z detaches. So does Esc from Claude's agent view.

## Where you left off, on every device

What you last looked at, what you were typing and how your bays are laid out live in atc, not in
one browser, so the phone and the desk agree. Each is a small file in the config dir
(`seen.json`, `drafts.json`, `bays.json`), and each change reaches open pages over `/api/events`.
They stay on the atc the page talks to, and are not passed to peers.

- **Seen marks**, for "since you last looked": `GET /api/seen` returns `{session: time}`;
  `PUT /api/seen` with `{sessionId, at}` records one, keeping the later of the two (no `at`, or one
  in the future, means now). Marks older than 30 days are dropped. Event `seen`: `{sessionId, at}`.
- **Drafts**: `GET /api/drafts` returns `{session: {text, at}}`; `PUT /api/drafts/<session>` with
  `{text}` saves one, empty text deletes it, the last write wins. Event `drafts`:
  `{sessionId, text, at}` (empty text when deleted). Drafts untouched for 30 days are dropped.
- **Bays** (a bay is a project, as the session list groups them): `GET /api/bays` returns
  `{order: [bay], memory: {bay: {sid, view, panes, at}}}`; `PUT /api/bays` with `{order}` saves
  the order; `PATCH /api/bays/<bay>` with any of `{sid, view, panes}` merges into that bay's memory
  (`panes` is whatever JSON the page keeps; `null` clears it). Event `bays`: the whole object.

Every write may carry `from` (any id the page picks), which comes back in its event, so a page can
tell its own echo from another device's change.
