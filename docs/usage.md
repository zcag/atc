# Usage and limits

The bar at the bottom of the session list shows how much of your Claude plan's current 5-hour
session and weekly limit you have used. Click it (or press `u`) for the usage page, across all
your sessions and machines: every limit with how far through its window you are, its pace and
reset time; then spend over the last 24 hours, 7, 30 or 90 days or all time, per day (per hour for
24 hours) by model; which hours you use it; where the cost goes (output, cache reads and writes);
and the bays, models, hosts and sessions that spent it. Pick a bar, bay, model or host and everything
else narrows to it, so a day's bar lists that day's biggest sessions. Every dollar figure
comes with `% wk`, its size in weeks of your plan's limit: 100% wk is one full week, worked out from
what this week has spent so far divided by its percentage. That one rate is used for every amount,
whichever weeks it was spent in, so $8,000 over a month reads as, say, 270% wk. All time reaches as far back as
the transcripts on disk: Claude Code deletes old ones (`cleanupPeriodDays` in its settings).

## Your time

**Time**, beside Spend at the top right (or `#/time`, or Time in the palette), is how long you were at atc: today, the last 7
or 30 days or all of it, for every Claude account or one. It has your time per day and bay, when in a day
you were in which bay, your stretches and how often you switched sessions in them, the hours, the devices, and each session's
time beside what Claude spent in it. Pick a day or a bay and the rest narrows to it.

The page counts 5-second ticks while it is visible and focused, for the session that is open, or for the screen (the board,
pages, settings) when none is. Typing, clicking, scrolling or touching, also inside a page a session showed you, keeps it
counting for 30 seconds. Moving the mouse doesn't, nor does the click or key that opened what is open, so a quick look counts
nothing. A longer pause counts its first 30 seconds only, even when you come back, since nothing
tells reading from being away. Two devices at once count once, and atc open in a session's browser
tab doesn't count. Ticks that couldn't be sent go out with the next ones, up to 14 minutes later.

It leaves out other apps and tabs, `atc attach` in a terminal, and calls, so it is less than the time you worked.
`time.json` in atc's config folder keeps each session's total per day and `time/<day>.jsonl` the times of day.

## Where the limits come from

Claude Code hands the current limits to its status line command each time it draws the line. `atc
setup` sets that command to `atc limits -tap`, which saves what it gets for atc to show. If you have
your own status line, `atc setup` leaves it alone and prints the line to add at the start of your
script:

```sh
input=$(cat); printf '%s' "$input" | atc limits -tap
```

So the limits are as current as the last status line a running session drew, and with no session
running atc shows the last reading it has.

## One session's cost

Each session's header shows its tokens and an estimated cost; **Usage** in its menu breaks that
down: input, output and cache tokens, models, turns, tool calls, subagents (which Claude Code keeps
in their own transcripts), wall time and how long Claude was working. Its amounts carry `% wk` too. The
week and 5-hour tiles count only what the session spent since that window opened. The cost is what the same
tokens would cost at Claude API list prices, an estimate for comparison, since a subscription is
not billed per token.

## Keeping sessions warm

Claude Code's prompt cache lasts an hour after its last use. A session you come back to later writes its whole
conversation into the cache again, which costs about 40 times what reading it does: on a 400k conversation, a few
dollars at API prices for one message. atc can keep the cache of idle sessions alive by typing a one-line
`[atc: keep-warm]` turn into them, the same one [agents get](presets-and-agents.md#keeping-its-cache-warm), turned on
per Claude account in `profiles.json`:

```json
[{"name": "personal", "keepWarm": {"pings": 3, "max": 6}}]
```

A session gets its first turn after 50 minutes on your turn and one every 50 minutes after, `pings` in all, which
keeps it warm until about 3.5 hours idle with 3. Not while you have typed into it, while it waits on a question or
permission, or once its cache has already expired. At most `max` sessions are warm at once; when they are all taken, a
session with a bigger conversation takes the place of the smallest. Agents keep their own `keepWarm`.

Whether a turn pays does not depend on the conversation's size, since reading and writing it both grow with it: it
pays when the session is resumed before the next turn about one time in 40. That is likely in the first hours after
you leave a session and rare after that, so a few turns catch most of what can be caught; more mostly add turns.

The turns show in the transcript as one **Kept warm** line, with what they cost and, once the session is resumed,
what they saved: what writing the cache again would have cost over reading it, from the resume's own token counts,
or that they saved nothing because the cache had expired by then. **Usage** has a **Kept warm** tile for the range:
the turns, their cost, what they saved and the difference. On an account with plan limits these are in `% wk`;
how much a cache read counts toward a plan's limits is not published, so treat that share as an estimate.

## Compacting a big conversation

Every message a session sends reads its whole conversation again, so the bigger it grows, the more each message
costs, and the more a cold resume costs to write back. A session waiting on you that is past 300k tokens and has had
at least 5 prompts shows its context on its row in the list and a **Compact** button in its header; **Compact…** is in
every session's menu too. A big session with fewer prompts is left alone: that is usually a fresh investigation, big
from what it read, and its next questions still need that material. It asks
what to keep in focus, if anything, and types `/compact <that>` into the session: Claude Code sums the conversation
up into a fresh context, usually 20 to 40k, in the same session, title and terminal. Everything before stays in the
transcript. It waits while the session works or waits on you, and while something is typed into its input box.

Change either number, or turn the suggestion off, in **Settings** (`ATC_COMPACT_AT`: `250k`, or `off`;
`ATC_COMPACT_PROMPTS`: `5`).

## More than one Claude account

Sessions in some folders can run on another Claude account, such as a company one for work:

```sh
atc profile add work ~/proj/work
CLAUDE_CONFIG_DIR=~/.claude-work claude auth login
```

The first makes `~/.claude-work`, a Claude Code config folder of the account's own: its own sign-in,
transcripts, history and background daemon. It links your settings, `CLAUDE.md`, skills, commands, agents and
plugins from `~/.claude` and copies your MCP servers (run it again to bring over ones you add later). Restart
atc and every new session under `~/proj/work` runs on that account; New session has a **Claude account** choice
to pick another, `atc new -profile` and the `start` tool take one, and a preset or an agent can name one with
`"profile"`. A session resumes on the account that keeps its transcript (`atc profile move <session> <name>` moves
it, with its whole conversation, and resumes it there if it was open), and its turn summaries are written
on that account too, so its text never goes through another. Sessions on another account carry its name on
their row and in `atc ls`. An entry in `profiles.json` with only a name, like `{"name": "personal"}`, names the
default account.

The usage page then has a switch per account, each with its own limits and spend. An account billed per token
has no limits to show, and for it the dollar figures are close to what it pays. `atc profile` lists the
accounts and whether each is signed in; `profiles.json` in atc's config folder holds them, on each machine.

## Private sessions

A private session keeps nothing:

```sh
atc profile add private -ephemeral
atc profile login private
```

The first makes an ephemeral profile. Its sessions keep their whole Claude Code folder (transcript, prompt history,
job, file history, temporary files) in `$XDG_RUNTIME_DIR/atc-private`, which is in memory and empties when the
machine restarts. `~/.claude-private` keeps only what outlasts that: a `CLAUDE.md` and `settings.json` of its own,
which you can change, and the long-lived token `atc profile login` gets from `claude setup-token`. The settings
turn off memory, keep Bash in Claude's sandbox (bubblewrap on Linux) with no network, deny edits outside the
session's folder and the tools that publish or message (artifacts, pushes, remote triggers), and allow WebFetch and
WebSearch; the profile has no MCP servers and no claude.ai connectors, and links nothing from `~/.claude`. Its
sessions run in `acceptEdits` mode whatever `ATC_CLAUDE_ARGS` says: skipping permissions would let them reach any
address without asking, so a command that wants the network asks you instead.

Restart atc and New session has a **Private** switch. A private session starts in an empty folder of its own. Your
agents can't list, read or write to it through atc, it is left out of history and the backlog, it gets no turn
summaries, and its pushes say only that it waits on you. Its drafts and uploads stay in memory too. **Erase** in
its menu ends it and deletes its conversation, folder and files; whatever is left at a restart goes with it.
Anthropic still receives the conversation as it does any other, and a process running as your user can still
read the folder while it exists. Linux only for now, since macOS has no folder in memory by default.
