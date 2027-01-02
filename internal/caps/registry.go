package caps

import (
	"cmp"
	"runtime"
	"strings"

	"github.com/zcag/atc/internal/settings"
)

const (
	Core      = "Core"
	Assistant = "Assistant"
	Calls     = "Calls"
	Phone     = "Phone"
	Machines  = "Machines"
	Browser   = "Browser"
	Models    = "Other models"
	Summaries = "Summaries"
	WhatsApp  = "WhatsApp"
)

// Groups is the order they are shown in.
var Groups = []string{Core, Assistant, Calls, Phone, Machines, Browser, Models, Summaries, WhatsApp}

const docs = "https://github.com/zcag/atc/blob/master/docs/"

func onMac(mac, other string) string {
	if runtime.GOOS == "darwin" {
		return mac
	}
	return other
}

// A guide is a page in docs/ with an optional anchor: "install#requirements" or "calls". docs_test.go checks each exists.
func GuideURL(guide string) string {
	page, anchor, ok := strings.Cut(guide, "#")
	if !ok {
		return docs + page + ".md"
	}
	return docs + page + ".md#" + anchor
}

// GuideName is a guide's title, from its anchor or its page.
func GuideName(guide string) string {
	page, anchor, _ := strings.Cut(guide, "#")
	s := strings.ReplaceAll(cmp.Or(anchor, page), "-", " ")
	return strings.ToUpper(s[:1]) + s[1:]
}

// MinClaude is the first Claude Code with background sessions and `claude agents` (its changelog, "Added agent view");
// atc is built on them. There is no upper bound.
const MinClaude = "2.1.139"

// All is the registry.
func All() []Cap {
	return []Cap{
		{
			ID: "claude", Title: "Claude Code", Group: Core, Why: "Every session is a Claude Code session.",
			Check: checkClaude,
			Fix: Fix{Command: "curl -fsSL https://claude.ai/install.sh | bash",
				Text:  "Install it, or update with `claude update`, so that `claude` is on the PATH of the user atc runs as. On Windows, run atc inside WSL. If it lives elsewhere, point ATC_CLAUDE_BIN at it in atc's environment.",
				Guide: "install#requirements"},
			Cost: "A Claude plan or an API key.",
		},
		{
			ID: "signin", Title: "Signed in to Claude", Group: Core, Why: "Claude Code can't start a session until it is signed in.",
			Needs: []string{"claude"}, Check: checkSignin,
			Fix: Fix{Command: "claude auth login", Text: "Run it in a terminal on this machine; it opens a browser, or prints a link to open on any device.", Guide: "install#requirements"},
		},
		{
			ID: "server", Title: "atc server", Group: Core, Why: "Serves this page, the sessions and everything else here.",
			Check: checkServer,
			Fix:   Fix{Command: "atc service install", Text: "Run it as a service, or start it by hand with `atc serve`.", Guide: "install#run-it-as-a-service"},
		},
		{
			ID: "git", Title: "git", Group: Core, Optional: true, Why: "Lets the transcript open the commits, files and issues a session mentions.",
			Check: checkGit,
			Fix:   Fix{Text: "Install git from your package manager, so that `git` is on the PATH of the user atc runs as. Without it, files named by their full path still open."},
			Cost:  "Free.",
		},
		{
			ID: "gh", Title: "GitHub CLI", Group: Core, Optional: true, Why: "Shows the title and state of an issue or PR a session mentions. The link itself works without it.",
			Check: checkGH,
			Fix:   Fix{Command: "gh auth login", Text: "Install gh, then sign in as the user atc runs as. Each machine shows what its own gh can read."},
			Cost:  "Free.",
		},
		{
			ID: "pages-site", Title: "Pages' own site", Group: Core, Optional: true, Why: "Pages keep an origin of their own, which an app embedded in a page (a Wisp link, a sign-in) needs. Without it they still work, sandboxed without one.",
			Needs:  []string{"reach"},
			Fields: []Field{{Key: "ATC_PAGES_URL", Label: "Address", Hint: "https://atc-pages.example", URL: true}},
			Check:  checkPagesSite,
			Fix:    Fix{Text: "Point a second name at atc, on another site than atc's address (not a subdomain of it), behind the same HTTPS, and enter it here. Restart atc after.", Guide: "pages#a-site-of-their-own"},
			Cost:   "Free.",
		},
		{
			ID: "wisp", Title: "Wisp links", Group: Core, Optional: true, Why: "Shows a message, draft or parcel a session links to in Wisp, your inbox, right under the message that mentions it. The link itself works without it.",
			Fields: []Field{{Key: "ATC_WISP", Label: "Wisp address", Hint: "https://wisp.example", URL: true},
				{Key: "ATC_WISP_HOSTS", Label: "Other addresses its links use (optional)", Hint: "https://inbox.example"}},
			Check: checkWisp,
			Fix:   Fix{Text: "Enter the address Wisp answers at, and let Wisp be framed by atc's address. Restart atc after.", Guide: "using#wisp-links"},
			Cost:  "Free.",
		},
		{
			ID: "shell", Title: "Shell", Group: Core, Optional: true, Why: "A plain terminal on this machine that does not need Claude Code: the way in when Claude is out of quota, broken or not running. tmux keeps each shell alive after you close its tab.",
			Check: checkShell,
			Fix:   Fix{Command: onMac("brew install tmux", "sudo apt install tmux"), Text: "Install tmux from your package manager, so that `tmux` is on the PATH of the user atc runs as.", Guide: "using#shells"},
			Cost:  "Free.",
		},
		{
			ID: "root", Title: "Root for agents", Group: Core, Optional: true, Why: "An agent that needs root asks here instead of needing your password: what your rules cover runs at once, the rest waits until you approve exactly that with your phone's fingerprint or screen lock.",
			Check: checkRoot,
			Fix:   Fix{Command: "sudo atc-root enroll", Text: "Build and install the atc-root service on this machine (Linux), then run this to add the phone that approves.", Guide: "root#set-it-up"},
			Cost:  "Free. A service that runs as root.",
		},
		{
			ID: "stt", Title: "Speech to text", Group: Core, Optional: true, Why: "The microphone in every prompt box: your words appear as you say them. WhatsApp voice notes and voice messages left from the phone's side key are read with it too.",
			Fields: []Field{{Key: "ATC_STT_URL", Label: "Speech to text (OpenAI-compatible)", Hint: "http://127.0.0.1:8000/v1/audio/transcriptions", URL: true},
				{Key: "ATC_STT_MODEL", Label: "Model", Hint: "whisper-1"},
				{Key: "ATC_DICTATE_LANGUAGE", Label: "Dictation language (a code like de, or auto)", Hint: "en"},
				{Key: "ATC_DICTATE_URL", Label: "A faster model for dictation (optional)", Hint: "http://127.0.0.1:8001/v1/audio/transcriptions", URL: true},
				{Key: "ATC_DICTATE_MODEL", Label: "Its name"}},
			Check: urlCheck("ATC_STT_URL", "The microphone in prompt boxes has nothing to write your words with."),
			Fix:   Fix{Text: "Point it at a Whisper server or a paid speech API. The browser also needs atc's HTTPS address before it gives a page the microphone.", Guide: "using#dictation"},
			Cost:  "A GPU or a paid key. Dictating sends the clip again as it grows, so a paid key is billed for several times the length you speak.",
		},
		{
			ID: "reach", Title: "HTTPS address", Group: Core, Optional: true, Why: "The address you reach atc at from other devices. Browsers only give a page the microphone over HTTPS.",
			Fields: []Field{{Key: "ATC_PUBLIC_URL", Label: "Address", Hint: "https://atc.example.com", URL: true}},
			Check:  checkReach,
			Fix:    Fix{Text: "Put atc behind HTTPS on your private network (Tailscale Serve, or Caddy with a certificate), never on the public internet, and enter the address it answers at.", Guide: "install#reach-it-from-other-devices"},
		},
		{
			ID: "hub", Title: "Assistant hub", Group: Assistant, Optional: true, Why: "Keeps the assistant one conversation across atc, WhatsApp and calls.",
			Needs: []string{"claude", "signin"}, Fields: []Field{{Key: "ATC_HUB", Label: "Hub address", Hint: "http://127.0.0.1:8820", URL: true}},
			Check: checkHub,
			Fix:   Fix{Command: "atc service install --only hub", Text: "Run the hub as a service on this machine, then enter its address here.", Guide: "assistant"},
			Cost:  "Plan tokens for what you ask it.",
		},
		{
			ID: "autonomy", Title: "What the assistant may do alone", Group: Assistant, Optional: true, Why: "On a call or on WhatsApp nobody can tap Allow, so what isn't allowed here is refused, and it hands that work to a session, which asks you as usual. An agent with \"talk\": true follows the same level while it is on a call, with its own folder.",
			Needs:  []string{"hub"},
			Fields: []Field{{Key: settings.AutonomyKey, Label: "limited: atc's tools and messaging you. daily: also reads your files, searches the web and keeps notes in its folder. full: anything, with no checks", Hub: true, Options: []string{settings.AutonomyDaily, settings.AutonomyLimited, settings.AutonomyFull}}},
			Check:  checkAutonomy,
			Fix:    Fix{Text: "Choose here, or in atc setup. For more than daily without going to full, add allow rules to Claude Code's settings: the assistant honours them.", Guide: "assistant#what-it-may-do-alone"},
		},
		{
			ID: "inbound", Title: "Messages from other apps", Group: Assistant, Optional: true, Why: "Another app (an inbox, a chat bridge) posts a message that waits on you to POST /api/inbound, and the assistant hears it in its news, so a call or \"what's new\" includes it. It is never a push: the app that sent it tells you itself.",
			Needs: []string{"hub"},
			Fields: []Field{{Key: "ATC_INBOUND_SECRET", Label: "Webhook secret: HMAC-SHA256 of the body in a *-Signature header", Secret: true},
				{Key: "ATC_INBOUND_LINK", Label: "Link to a message, filled from its fields", Hint: "https://inbox.example/c/{conversationId}"}},
			Check: checkInbound,
			Fix:   Fix{Text: "Point the app's webhook at https://<atc>/api/inbound and give both the same secret.", Guide: "assistant#messages-from-other-apps"},
		},
		{
			ID: "calls", Title: "Calls with the assistant", Group: Calls, Optional: true, Why: "Talk to the assistant by voice, from this page or the phone app.",
			Needs: []string{"hub", "call-line", "talker", "voice-engine"},
			Fix:   Fix{Text: "Set up what it still needs, in the rows below.", Guide: "calls"},
			Cost: onMac("2 CPU cores or more, about 2 GB of disk, and plan tokens for the assistant. The Mac has to stay awake: closing the lid ends a call. An Intel Mac gets a plainer voice.",
				"2 CPU cores or more, about 2 GB of disk, and plan tokens for the assistant; a GPU gives a better voice."),
		},
		{
			ID: "agent-calls", Title: "Talking to agents on a call", Group: Calls, Optional: true, Why: "An agent with \"talk\": true in its agent.json can take the line from the assistant during a call.",
			Needs: []string{"calls"},
			Fix:   Fix{Text: "Set up calls, then add \"talk\": true to the agent.json of each agent you want to talk to.", Guide: "calls#talking-to-an-agent"},
			Cost:  "A Claude process per agent for the length of the call, plus plan tokens.",
		},
		{
			ID: "dial", Title: "Calling someone else", Group: Calls, Optional: true, Why: "atc dial has the phone line call anyone the user asks for, a guest or not, about something; the guests' conversation talks to them with the brief and takes their call back until it ends properly.",
			Needs: []string{"calls", "hub"},
			Fix:   Fix{Text: "Set up calls with a phone line (a SIM or WhatsApp on the call line's device), and the hub, whose guests' conversation takes these calls.", Guide: "calls#calling-someone-else"},
			Cost:  "A call from the line's own number, and plan tokens for the guests' conversation.",
		},
		{
			ID: "call-line", Title: "Call line", Group: Calls, Optional: true, Why: "The service that carries a call's audio between your device and the talker.",
			Fields: []Field{{Key: "ATC_CALL_LINE", Label: "Call line address", Hint: "http://127.0.0.1:8807", URL: true, Hub: true}},
			Check:  checkCallLine,
			Fix:    Fix{Command: "atc voice install", Text: "Sets up the whole call stack on this machine, or run the call line yourself and enter its address here.", Guide: "calls"},
		},
		{
			ID: "talker", Title: "Talker", Group: Calls, Optional: true, Why: "Holds the call: hears you, knows when you are done, and speaks the assistant's words.",
			Needs: []string{"call-line"}, Check: checkTalker,
			Fix:  Fix{Command: "atc voice install", Text: "Installs the talker with the call line.", Guide: "calls"},
			Cost: onMac("The CPU, for speech in and out.", "A GPU, or a CPU with slower replies, for speech in and out."),
		},
		{
			ID: "second-reading", Title: "Second reading on calls", Group: Calls, Optional: true, Why: "Reads longer turns on a call with a Whisper server as well, and gives the assistant both readings when they differ. Without it the assistant has only the streaming transcriber's reading, which can flip a word's meaning.",
			Needs: []string{"talker"}, Check: checkSecondReading,
			Fix:  Fix{Text: "In voice.env set TALK_STT to a Whisper server and TALK_ARGS=\"--second-all <language>\", optionally TALK_STT_WORDS to words it gets wrong, then run atc voice install.", Guide: "calls"},
			Cost: "A Whisper server that answers within about a second, on every longer turn.",
		},
		{
			ID: "voice-engine", Title: "Voice engine", Group: Calls, Optional: true, Why: "Turns the assistant's words into speech. Without it a call connects and stays silent.",
			Needs: []string{"call-line"}, Check: checkVoiceEngine,
			Fix: Fix{Command: "atc voice install", Text: onMac("Installs it with the call line, or --tts-url uses your own voice server; its log is /tmp/delta-tts.log.", "Installs it with the call line, or --tts-url uses your own voice server; its log is journalctl --user -u delta-tts."), Guide: "calls#your-own-voice-server"},
		},
		{
			ID: "voices", Title: "Voice picker", Group: Calls, Optional: true, Why: "Lists the voices to choose from, plays samples and keeps your pick. Without it a person's voice doesn't change the call's, which speaks with the voice in voice.env.",
			Fields: []Field{{Key: "ATC_CALL_VOICES", Label: "Voices address", Hint: "http://127.0.0.1:8812", URL: true}},
			Check:  checkVoices,
			Fix:    Fix{Command: "atc voice install", Text: "The voice engine answers it, so this comes with calls. A service of your own that answers /api/voices works too: enter its address here.", Guide: "calls"},
		},
		{
			ID: "face", Title: "Live faces", Group: Calls, Optional: true, Why: "Draws a character as video while it speaks, from the voice itself. Without it the drawn characters still move with the voice.",
			Fields: []Field{{Key: "ATC_CALL_FACE", Label: "Face service address", Hint: "http://127.0.0.1:8843", URL: true}},
			Needs:  []string{"talker"}, Check: checkFace,
			Fix:  Fix{Text: "Run a service that speaks atc's face protocol, set TALK_FACE in voice.env to its /voice and its address here.", Guide: "calls#live-faces"},
			Cost: "A GPU while a call with such a character is on.",
		},
		{
			ID: "persons", Title: "Persons", Group: Calls, Optional: true, Why: "Who the assistant is in each language: a name, a character, a room and a voice.",
			Check: checkPersons,
			Fix:   Fix{Command: "atc app characters", Text: "Downloads the built-in characters and rooms. Your own go in the same place, personas/ and personas/_rooms/ in the app folder. Persons are changed under Settings, Persons.", Guide: "calls"},
		},
		{
			ID: "push", Title: "Phone notifications", Group: Phone, Optional: true, Why: "A push when a session waits on you or answers what you wrote to it.",
			Check:  checkPush,
			Fields: []Field{{Key: "ATC_APNS_KEY", Label: "APNs key file (.p8), for the iOS app", Hint: "~/.config/atc/apns.p8"}, {Key: "ATC_APNS_KEY_ID", Label: "APNs key ID"}, {Key: "ATC_APNS_TEAM_ID", Label: "Apple team ID"}},
			Fix:    Fix{Text: "Install the app and a UnifiedPush distributor such as ntfy on the phone, then open the app once so it registers. The iOS app needs an APNs key from the Apple developer account.", Guide: "android"},
		},
		{
			ID: "push-revive", Title: "Restart a phone's push app", Group: Phone, Optional: true, Why: "When a phone has heard no push for 10 minutes, atc runs your command with the phone's name to restart its push app (at most once per 30 minutes), then tells you whether pushes got through again.",
			Needs:  []string{"push"},
			Fields: []Field{{Key: "ATC_PUSH_REVIVER", Label: "Command that restarts a phone's push app, given its name", Hint: "~/.local/bin/push-revive"}},
			Check:  checkPushReviver,
			Fix:    Fix{Text: "A command of yours that reaches the phone (adb, for one) and restarts its push distributor, exiting non-zero when it can't. Without it atc only tells you.", Guide: "android#notifications"},
		},
		{
			ID: "app", Title: "Android app", Group: Phone, Optional: true, Why: "The folder atc serves the app and its updates from.",
			Fields: []Field{{Key: "ATC_APP_DIR", Label: "App folder", Hint: "~/.local/share/atc/app"}},
			Check:  checkApp,
			Fix:    Fix{Command: "atc app update", Text: "Download the latest app, or build your own with make android and publish it into that folder.", Guide: "android"},
			Cost:   "The Android SDK on the machine that builds it.",
		},
		{
			ID: "endings", Title: "Why sessions stopped", Group: Core, Optional: true, Why: "Says on a stopped session who stopped it, or what ended it: Claude's daemon closing it for memory, the kernel killing a process when memory ran out, a crash or an update. Without the kernel log it can't see memory kills.",
			Needs: []string{"claude"}, Check: checkEndings,
			Fix: Fix{Command: onMac("", "sudo usermod -aG systemd-journal $USER"),
				Text: onMac("Claude's daemon writes its log once a background session has run. On macOS atc reads only that log; memory kills show as the daemon's own lines.",
					"Claude's daemon writes its log once a background session has run. To see the kernel's memory kills atc needs to read the kernel log: add its user to the systemd-journal group and restart atc.")},
			Cost: "Reads Claude's daemon log and the kernel log every 15 seconds.",
		},
		{
			ID: "profiles", Title: "Claude accounts", Group: Core, Optional: true, Why: "Runs the sessions in some folders on another Claude account, such as work on a company one, each with its own sign-in, transcripts and usage. Any device can hide an account's sessions everywhere at once (h, or Settings).",
			Needs: []string{"claude"}, Check: checkProfiles,
			Fix: Fix{Command: "atc profile add work ~/proj/work",
				Text: "Makes a config folder for the account, sharing your settings, CLAUDE.md, skills and MCP servers, and has new sessions under those folders use it. Then sign it in with the command it prints."},
			Cost: "Whatever that account is billed; atc only reads its transcripts.",
		},
		{
			ID: "keep-warm", Title: "Keeping agents' cache warm", Group: Core, Optional: true, Why: "Claude Code's prompt cache lasts an hour; an agent that wakes later rebuilds its whole conversation at 40 times the price of reading it. An agent with \"keepWarm\" in its agent.json gets a one-line turn every 50 minutes while it sits idle, which atc hides everywhere but token use.",
			Needs: []string{"claude"},
			Fix:   Fix{Text: "Add \"keepWarm\": \"6h\" (how long after its last turn to keep it up) to the agent.json of an agent that wakes every few hours.", Guide: "presets-and-agents#keeping-its-cache-warm"},
			Cost:  "One short turn per agent every 50 minutes while idle, each about a fortieth of a rebuild, until keepWarm runs out.",
		},
		{
			ID: "keep-warm-hub", Title: "Keeping the assistant's cache warm", Group: Core, Optional: true, Why: "The assistant and the guests' conversation run in the hub, not as sessions, so the other keep-warm settings don't reach them. The hub gives an idle one a one-line turn every 50 minutes, for 3 hours after its last real turn, and keeps it out of every channel.",
			Needs: []string{"claude"},
			Fix:   Fix{Text: "On by default. atc hub -keep-warm 3h (or ATC_HUB_KEEP_WARM in atc-hub's environment) sets how long; 0 turns it off.", Guide: "assistant#keeping-its-cache-warm"},
			Cost:  "Up to three short turns per idle stretch, each about a fortieth of rebuilding the conversation.",
		},
		{
			ID: "compact", Title: "Suggesting a compact", Group: Core, Optional: true, Why: "Every message a session sends reads its whole conversation again, so a big one makes each message cost more. A session waiting on you that is both big and long shows its context on its row and a Compact button, which types /compact into it: Claude Code sums the conversation up into a small context, in the same session, with what you want it to keep in focus. A big one with few prompts is left alone: that is usually a fresh investigation whose material the next questions still need.",
			Needs: []string{"claude"},
			Fields: []Field{{Key: settings.CompactAtKey, Label: "Past this many tokens; off never suggests it", Hint: "300k"},
				{Key: settings.CompactPromptsKey, Label: "And at least this many prompts", Hint: "5"}},
			Check: checkCompact,
			Fix:   Fix{Text: "On by default: past 300k after at least 5 prompts. Change either or turn it off here.", Guide: "usage#compacting-a-big-conversation"},
			Cost:  "Nothing until you press Compact; then one turn that reads the conversation and writes a summary.",
		},
		{
			ID: "keep-warm-sessions", Title: "Keeping sessions' cache warm", Group: Core, Optional: true, Why: "A session you come back to more than an hour after its last turn writes its whole conversation into the cache again, at 40 times the price of reading it. With \"keepWarm\" on a Claude account, atc types a one-line turn into that account's idle sessions every 50 minutes, a few times, so a resume within a few hours reads the cache instead. Usage shows what the turns cost against what they saved.",
			Needs: []string{"claude"}, Check: checkKeepWarm,
			Fix:  Fix{Text: "Give the account's entry in profiles.json \"keepWarm\": {\"pings\": 3, \"max\": 6}: at most 3 turns per idle stretch, keeping it warm until about 3.5 hours idle, and at most 6 sessions warm at once, the biggest first. Then restart atc.", Guide: "usage#keeping-sessions-warm"},
			Cost: "Each turn reads the conversation, about a fortieth of writing it again. Most sessions kept warm are not resumed in time, which is why it stops after a few turns.",
		},
		{
			ID: "private", Title: "Private sessions", Group: Core, Optional: true, Why: "Sessions that keep nothing: what they write stays in memory and is erased when you delete them or the machine restarts. Your agents can't see them, pushes don't say what they said, and they run without your instructions, memory or MCP servers, writing only in their own folder.",
			Needs: []string{"claude"}, Check: checkPrivate,
			Fix: Fix{Command: onMac("", "atc profile add private -ephemeral && atc profile login private"),
				Text: onMac("Not on macOS yet: it has no folder in memory for them.",
					"Makes the profile, whose instructions and settings you can change in ~/.claude-private, and signs it in with a long-lived token (claude setup-token). Claude's sandbox needs bubblewrap. Then restart atc."),
				Guide: "usage#private-sessions"},
			Cost: "Your Claude plan; nothing kept.",
		},
		{
			ID: "peers", Title: "Other machines", Group: Machines, Optional: true, Why: "Lists the sessions of your other machines here too.",
			Check: checkPeers,
			Fix:   Fix{Text: "List them in peers.json in atc's config folder, each with its name, url and token (`atc token` on that machine).", Guide: "machines"},
		},
		{
			ID: "browser", Title: "Shared browser", Group: Browser, Optional: true, Why: "Gives sessions their own tabs in a browser, which you see and can click in here.",
			Fields: []Field{{Key: "ATC_BROWSER", Label: "Chrome debug address", Hint: "http://127.0.0.1:9222", URL: true}},
			Check:  checkBrowser,
			Fix:    Fix{Text: "Run a Chrome with --remote-debugging-port=9222 and a profile of its own, then enter its address here.", Guide: "browser"},
			Cost:   "The memory an always-on browser takes.",
		},
		{
			ID: "engines", Title: "Engines", Group: Models, Optional: true, Why: "Other models that new sessions can run on.",
			Check: checkEngines,
			Fix:   Fix{Text: "List them in engines.json in atc's config folder.", Guide: "models#other-models"},
			Cost:  "A paid key or your own GPU, depending on the model.",
		},
		{
			ID: "opencode", Title: "opencode", Group: Models, Optional: true, Why: "Runs and shows opencode sessions next to Claude's.",
			Fields: []Field{{Key: "ATC_OPENCODE", Label: "opencode server address", Hint: "http://127.0.0.1:4096", URL: true}},
			Check:  checkOpenCode,
			Fix:    Fix{Command: "atc service install --only opencode", Text: "Runs the opencode server as a service, once opencode is installed, and sets this address.", Guide: "models#opencode"},
			Cost:   "A paid key or your own GPU, depending on the model.",
		},
		{
			ID: "summary", Title: "Summaries", Group: Summaries, Optional: true, Why: "A finished turn's final message, in short, on its row.",
			Needs: []string{"claude"},
			Fields: []Field{{Key: "ATC_SUMMARY", Label: "off turns them off", Hint: "off"},
				{Key: "ATC_SUMMARY_URL", Label: "Your own model (OpenAI-compatible)", Hint: "http://127.0.0.1:11434/v1/chat/completions", URL: true},
				{Key: "ATC_SUMMARY_MODEL", Label: "Model", Hint: "haiku"}},
			Check: checkSummary,
			Fix:   Fix{Text: "On by default. Point them at your own model to spend no plan tokens, or turn them off.", Guide: "summaries#what-it-costs-and-how-to-change-it"},
			Cost:  "Plan tokens for every finished turn (haiku), unless they run on your own model.",
		},
		{
			ID: "whatsapp", Title: "WhatsApp", Group: WhatsApp, Optional: true, Why: "Talk to the assistant on WhatsApp, through an OpenWA gateway on a number of its own.",
			Needs: []string{"hub"},
			Fields: []Field{{Key: "ATC_WHATSAPP_URL", Label: "Gateway address", Hint: "http://127.0.0.1:2785", URL: true},
				{Key: "ATC_WHATSAPP_KEY", Label: "API key", Secret: true},
				{Key: "ATC_WHATSAPP_SESSION", Label: "Session id"},
				{Key: "ATC_WHATSAPP_OWNER", Label: "Your number", Hint: "12025550100", Hub: true},
				{Key: "ATC_WHATSAPP_SECRET", Label: "Webhook secret, 16 characters or more", Secret: true},
				{Key: "ATC_WHATSAPP_HOOK", Label: "Webhook address atc is reached at", URL: true},
				{Key: "ATC_WHATSAPP_ALERTS", Label: "Group for atc's own alarms (optional, else your chat)", Hint: "alarms"}},
			Check: checkWhatsApp,
			Fix:   Fix{Text: "Run an OpenWA gateway, link a WhatsApp account to it, and fill these in.", Guide: "whatsapp#whatsapp"},
			Cost:  "A second phone number, and plan tokens for the assistant.",
		},
		{
			ID: "wa-groups", Title: "WhatsApp groups", Group: WhatsApp, Optional: true, Why: "Lets atc's account take part in the WhatsApp groups you are in with it: add the account to a group and the guests' conversation reads along and answers when it should, so a guest is the same person to it in a group and in their own chat.",
			Needs: []string{"whatsapp", "hub"}, Check: checkGroups,
			Fix:  Fix{Text: "Set up the hub. Give the guests' conversation the tools your groups need in ~/guests/mcp.json.", Guide: "whatsapp#groups"},
			Cost: "Plan tokens: one turn of the guests' conversation for every message in those groups.",
		},
		{
			ID: "agent-groups", Title: "Agents' own groups", Group: WhatsApp, Optional: true, Why: "An agent with \"whatsapp\": true in its agent.json gets a WhatsApp group of its own with you: what you write there goes to it and its replies and atc wa come back there. Every other session's atc wa goes to one more group, Sessions, so your chat with the account stays the assistant's.",
			Needs: []string{"whatsapp", "hub"}, Check: checkAgentGroups,
			Fields: []Field{{Key: "ATC_WHATSAPP_GROUP_MAKER", Label: "Command that makes a group when OpenWA can't (optional)", Hint: "~/.local/bin/make-wa-group"}},
			Fix:    Fix{Text: "Set up the hub, then add \"whatsapp\": true to the agent.json of each agent that should have a group; atc makes the groups within ten minutes.", Guide: "whatsapp#agents-own-groups"},
			Cost:   "A Claude process per agent while you write to it (it closes 15 minutes after the last message), plus plan tokens.",
		},
		{
			ID: "tts", Title: "Voice notes: speaking", Group: WhatsApp, Optional: true, Why: "Answers a voice note with one. Only WhatsApp voice notes use this.",
			Needs: []string{"whatsapp"},
			Fields: []Field{{Key: "ATC_TTS_URL", Label: "Text to speech (OpenAI-compatible)", Hint: "http://127.0.0.1:8000/v1/audio/speech", URL: true},
				{Key: "ATC_TTS_MODEL", Label: "Model", Hint: "tts-1"},
				{Key: "ATC_TTS_VOICE", Label: "Voice", Hint: "alloy"}},
			Check: urlCheck("ATC_TTS_URL", "Voice notes get a written answer."),
			Fix:   Fix{Text: "Point it at a speech server or a paid speech API. ATC_TTS_<LANG>_URL adds one for a language this one can't speak.", Guide: "whatsapp#speech-services"},
			Cost:  "A GPU or a paid key.",
		},
		{
			ID: "speech-llm", Title: "Voice notes: shortening", Group: WhatsApp, Optional: true, Why: "Condenses a long reply into what would be said out loud. Only WhatsApp voice notes use this.",
			Needs: []string{"tts"},
			Fields: []Field{{Key: "ATC_SPEECH_LLM_URL", Label: "Model address (OpenAI-compatible)", Hint: "http://127.0.0.1:11434/v1/chat/completions", URL: true},
				{Key: "ATC_SPEECH_LLM_MODEL", Label: "Model"}},
			Check: urlCheck("ATC_SPEECH_LLM_URL", "Voice notes read the reply as written."),
			Fix:   Fix{Text: "Point it at a small local model.", Guide: "whatsapp#speech-services"},
			Cost:  "A GPU or a paid key.",
		},
	}
}

func byID(id string) Cap {
	for _, c := range All() {
		if c.ID == id {
			return c
		}
	}
	return Cap{}
}
