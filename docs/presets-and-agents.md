# Presets and agents

## Presets

Name the sessions you start often, each with its folder and standing instructions, in
`presets.json` in atc's config folder (`~/.config/atc/` by default) on the machine they run on:

```json
[
  { "name": "reviewer", "dir": "~/work/app", "brief": "REVIEWER.md" },
  { "name": "notes", "dir": "~/notes", "brief": "~/notes/assistant.md", "worktree": false }
]
```

They show as one-tap choices in New session (from every machine), as `atc new -p reviewer`, and
to the assistant ("start the reviewer"). `brief` is a file, relative to `dir` or absolute,
read fresh at each start and given to Claude as instructions rather than as your first message, so
the session's title comes from what you actually ask. `args` adds Claude Code flags; `worktree`
starts it in its own git worktree.

A preset is a template you start by hand. For something that runs on its own and keeps one
conversation, make an [agent](#agents).


## Starter agents

A machine with no agents folder gets six to start from (`starter/agents` in the source), with **no schedule**, so they spend
nothing until you wake one or give it one. Delete any you don't want: they don't come back. To switch one on, add the
line from this table to its `agent.json`. Each needs what its brief says: a mail tool, your repositories, your alerts.

| Agent | What it does | Suggested |
|---|---|---|
| Email | reads your mail onto a page, and never sends | none: you wake it |
| Tracker | keeps one list of everything open | `"every": "3h"` |
| Shopping | researches your list, rechecks price and stock | `"every": "1d"` |
| Invoice | prepares each period's invoice | `"every": "2w", "from": "<first date>T09:00"` |
| Reviewer | reads pull requests with no review | `"every": "15m", "check": "./prs-without-review.sh"` |
| Ops | looks into firing alerts | `"every": "2m", "check": "./unresolved-alerts.sh"` |

## Agents

An agent is one standing conversation under one name, for something you come back to: your mail,
an invoice, CI alerts. It is a folder under `agents.d/` in atc's config folder, or under
`ATC_AGENTS`. Point that at a synced folder and every machine sees the same agents; each one runs
only the agents whose `host` names it.

```
email/
  agent.json      what atc needs (below)
  brief.md        its standing instructions, read fresh at every start
  settings.json   optional: Claude Code settings (permissions), passed as --settings
  mcp.json        optional: MCP servers, passed as --mcp-config
  notes.md        what it keeps across conversations (it writes this itself)
```

```json
{ "host": "desktop", "title": "Email", "icon": "mail", "color": "blue",
  "every": "5m", "check": "./check.sh", "prompt": "Unread mail to triage.",
  "reset": { "quiet": "6h", "over": 80000 } }
```

- `host` (required): the machine it runs on.
- `title`, `icon` (one of mail, sun, present, lira, target, inbox, calendar, chart, pr, globe,
  pulse, doc, or an emoji) and `color` (blue, amber, violet, green, red, teal, pink, orange, slate,
  or a hex color): how it looks.
- `dir`: the folder its conversation works in, default the agent's own folder. With one, its
  conversation also shows in that project's tab. `args`: more Claude Code flags.
- `every`, `from`, `check`, `prompt`: when it wakes up (below). `prompt` also starts its first
  conversation from atc.
- `reset`: when its conversation starts over (below).
- `keepWarm`: a duration such as `6h`, off by default: keeps its prompt cache warm while it sits idle, for that long
  after its last turn ([below](#keeping-its-cache-warm)).
- `talk`: `true` lets the user talk to it directly on a call ([Talking to an agent](calls.md#talking-to-an-agent)), off
  by default, and [what it may do there](#on-a-call) follows the assistant's level. `person` names who it sounds and looks like there, and `background` a background of its own over theirs. Settings, Persons sets both.
  `language` (`en`, `tr`…) is the one the call switches to while it is on the line.
- `whatsapp`: `true` gives it a WhatsApp group of its own with the user, where they write to it and it writes to them
  ([Agents' own groups](whatsapp.md#agents-own-groups)); there it may do what it may [on a call](#on-a-call).
- `share`: `{"page": "items", "about": "what it holds"}` names the page whose state other sessions
  read with the `state` tool, so the assistant answers "what's open?" from it instead of asking the
  agent. Give that state a `headline` and `badge` and keep its keys small and named (`counts`
  apart from `items`), since a reader can ask for single keys.

Edits apply without a restart: atc rereads the folders, and the brief is read at every start and
resume. Before the brief, atc tells the agent its name and folder, that it keeps durable things in
`notes.md`, and when to park itself.

### One conversation

Every message reaches the same conversation: the running one, the last one resumed, or a new one
when it has none. A message that arrives mid-turn waits for the turn to end (Claude Code queues it).
Its pages belong to the agent (`@name`), not to one conversation, so they and their state carry
across. Its sessions carry its title, and `@name` names its current conversation anywhere a session
is named: `atc send @email`, `atc attach @email`, `atc state @email inbox`, and the MCP tools.

### On a call

Nobody can tap Allow on a call, so while an agent with `"talk": true` is on the line it may do what
[the assistant's level](assistant.md#what-it-may-do-alone) allows (`ATC_ASSISTANT_AUTONOMY`), with its own folder where the
assistant has its own:

| Level | On a call it may |
|---|---|
| `limited` | use atc's tools, show you pages and reach you (`atc show`, `atc open`, `atc wa`, `atc call`, `atc notify`) |
| `daily`, the default | also read your files, search the web and edit files in its folder |
| `full` | do anything Claude can, with no checks |

- **Its `settings.json` decides first.** A deny there wins at every level, `full` included: a denied atc tool is not even
  offered to it. Its allow rules add to the level.
- **Guests aren't its to add.** The assistant's `daily` also has `atc guest`; an agent's doesn't, since a guest gets a channel to you and
  only the assistant's brief says to add one only when you ask. `full`, or `--dangerously-skip-permissions` in `ATC_CLAUDE_ARGS`, has no such limit.
- **What it can't change.** At `limited` and `daily` it may not edit what decides what it may do next time it starts: `agent.json`,
  `brief.md`, `settings.json`, `mcp.json`, `CLAUDE.md`, `.claude/` and the script its `check` runs.
- **Off the call** nothing carries over: it goes back to the background with its usual permissions, and asks you there.
- **`ATC_CLAUDE_ARGS` with `--dangerously-skip-permissions`** already turns permissions off for every session atc starts, so the
  level adds nothing to a line then. Denies still win.

### Waking it

On a schedule: with `every` (`90s`, `5m`, `1h`, or whole days and weeks: `1d`, `2w`) it wakes on that
interval with `prompt`. With `from`, a local date and time, wake-ups land on `from` plus whole
multiples of `every` (`"every": "2w", "from": "2026-03-06T09:00"` is every second Friday at 09:00),
keeping the wall-clock time across daylight saving. With `check`, a shell command run in the agent's
folder, it wakes only when that exits 0 and prints something, and the message is `prompt` followed by
what it printed. A check gets a minute. A wake-up is skipped while the conversation is working or
needs you, and one missed while atc was down is not made up. Each decision is in the journal
(`agent email: …`).

From anything: `atc send @name [text]` (stdin when no text), or

```sh
curl -H "Authorization: Bearer $TOKEN" --data-binary @alert.json "https://atc.example/api/agents/cicd/message?from=grafana"
```

The body is `{"text": ...}` or anything else as it came (a Grafana alert, a CI payload); empty, it is
the agent's `prompt`. With `from`, the message starts `[message from grafana]` and the request
answers 202 at once, so a webhook never times out and retries. Any machine takes it: atc forwards it
to the agent's `host`. A Grafana webhook contact point with that URL and the token as its
Authorization header is all it takes; Grafana's grouping and repeat interval are the throttle.

### Its folder

An agent starts in a folder Claude Code doesn't trust yet the same way a session does: atc records
the yes itself ([Install](install.md#notes)). The one folder no agent can use is your home folder,
where Claude Code won't run a background session; its row says so and its schedule doesn't run.

### Parking

A parked agent is out of the session list (its row stays in the Agents tab) and sends no pushes. It
parks itself when its work with you is done, with atc's `park` tool or `atc park`, and you can park it
by hand. A wake-up leaves it parked: it works out of sight and unparks itself (`park` with `unpark`)
only when it has something for you. Typing to it unparks it. A question or a permission prompt brings
it back even while parked (this holds for any parked session).

### Starting over

Parked, when the conversation has been quiet for `reset.quiet` (default 6h) and is past `reset.over`
tokens (80k), or quiet for `reset.capQuiet` (10m) and past `reset.cap` (150k). An agent you are
working with (not parked) only by the first rule, so a short pause in the work never ends it, and not
while you have typed into its terminal since its last turn. atc asks it for a handover note, starts a
new conversation with that note as its first message, parked only if the old one was, and takes the
old one off Claude's list under a dated name, its transcript kept. A conversation that was not parked
opens by telling you where things stand: what is open, what waits on you, what it was in the middle of. A conversation with nothing in it since it
started over is left alone, so an idle agent never starts over twice. **Start over** in its menu does
it now. An agent can start itself over with atc's `start_over` tool or `atc start-over` (`atc
start-over @name` for another): since it is mid-turn when it asks, atc marks the conversation and
starts it over once that turn ends, so its reply lands first. A Start over asked while the agent works,
waits on a question or is on a call waits the same way. The notes are in `agents/<name>/` in atc's config folder. This is the assistant's rule too
(`internal/startover`).

### Keeping its cache warm

Claude Code's prompt cache lasts an hour from its last use. An agent that wakes later finds it gone and
writes its whole conversation to the cache again, which costs about 40 times what reading it does: on a
100k conversation that rebuild is most of what a quiet wake-up costs. With `keepWarm`, atc types a
one-line `[atc: keep-warm]` prompt into the agent once its turn has been over for 50 minutes (parked
or not, but not while you have typed into its terminal since that turn), and again every 50 minutes, until `keepWarm` has passed since its last real turn. The agent
answers `ok`. atc leaves that turn out of everything but token use: the session's last prompt, reply,
time, summary, pushes, the feed and the start-over rule all still see its last real turn.

It pays for an agent that wakes every few hours (a sweep every 3h is the clear case). For one that wakes
once a day or less, the pings cost about what they save, so leave it off or keep `keepWarm` short.

### In the UI

An agent's conversation is a session like any other, under the agent's title and icon. The **Agents**
tab (the robot icon next to All in the project tabs) lists them the way a project tab lists its
sessions, parked ones included, with the same dots; agents with no conversation yet are listed below
by name. An agent with a `dir` also shows in that project's tab; the rest stay out of the project
tabs. Picking an agent on the Agents screen opens its conversation beside the list, the stopped one
if none is running. **Opens on** in its details says what comes up, there and everywhere else its conversation opens: its page beside the
conversation (the default; the conversation alone where there is no room for both), the page alone, or the conversation alone, and which
page. It is saved as `opens` (`"page"` or `"conversation"`) and `openPage` in `agent.json`; with no `openPage` it is the page it shares,
else its latest. It wins over whatever you last had open there. An agent's tag, in place of the project tag,
and **Agent details** in the session's menu open its details: what it is doing, when it wakes and when next, its check and prompt, when it starts over and last
did, its pages and folder, with Open (or Start), Wake, Park and Start over. The assistant (the hub's
conversation, see [The assistant](assistant.md)) is listed there too, with its own reset rule and no
dot while it is idle, since it never parks; `POST /api/agents/assistant/message` reaches it as another
session would. It opens with its page beside the conversation, and **Start over** is in its menu with
Park. A note from its page reaches its conversation even when it is stopped.

`GET /api/agents` lists the agents of every machine with their behaviour, current conversation, and
page `headline` and `badge`. `POST /api/agents/<name>/reset` starts one over.
