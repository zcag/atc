package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zcag/atc/internal/claude"
	"github.com/zcag/atc/internal/history"
	"github.com/zcag/atc/internal/hub"
	"github.com/zcag/atc/internal/pages"
	"github.com/zcag/atc/internal/sessions"
	"github.com/zcag/atc/internal/startover"
	"github.com/zcag/atc/internal/store"
)

const agentRef = "@"

// Agent is a standing conversation defined by a folder: agent.json, brief.md, and settings.json
// and mcp.json when they are there, all read fresh each time it starts or resumes.
type Agent struct {
	Name    string     `json:"name"`
	Folder  string     `json:"folder"`
	Host    string     `json:"host"`
	Title   string     `json:"title,omitempty"`
	Icon    string     `json:"icon,omitempty"`
	Color   string     `json:"color,omitempty"`
	Dir     string     `json:"dir,omitempty"`
	Args    []string   `json:"args,omitempty"`
	Profile string     `json:"profile,omitempty"`
	Every   string     `json:"every,omitempty"`
	From    string     `json:"from,omitempty"`
	Check   string     `json:"check,omitempty"`
	Prompt  string     `json:"prompt,omitempty"`
	Reset   *resetSpec `json:"reset,omitempty"`
	// KeepWarm, a duration, keeps its prompt cache from expiring while it sits idle, for up to that long after its last turn.
	KeepWarm string `json:"keepWarm,omitempty"`
	Share    *share `json:"share,omitempty"`
	// Talk lets the user talk to it directly on a call; Person is who it sounds and looks like there, and Background
	// replaces the background of whoever that is. Language is the one the call switches to while it is on the line.
	Talk       bool   `json:"talk,omitempty"`
	Person     string `json:"person,omitempty"`
	Background string `json:"background,omitempty"`
	Language   string `json:"language,omitempty"`
	// WhatsApp gives it a WhatsApp group of its own with the user, where they write to it and it writes to them.
	WhatsApp bool `json:"whatsapp,omitempty"`
	// Opens is what its conversation shows when opened: "" its page beside it, "page" that page alone, "conversation" no page.
	// OpenPage names that page; left out, it is the page it shares, else its latest.
	Opens    string `json:"opens,omitempty"`
	OpenPage string `json:"openPage,omitempty"`
	Err      string `json:"error,omitempty"`
}

// share names the page whose state the agent keeps for other sessions to read, and what it holds.
type share struct {
	Page  string `json:"page"`
	About string `json:"about,omitempty"`
}

type resetSpec struct {
	Quiet    string `json:"quiet,omitempty"`
	Over     int    `json:"over,omitempty"`
	CapQuiet string `json:"capQuiet,omitempty"`
	Cap      int    `json:"cap,omitempty"`
}

func loadAgents(root string) []Agent {
	root, err := expand(root)
	if err != nil {
		return nil
	}
	ents, _ := os.ReadDir(root)
	var out []Agent
	for _, e := range ents {
		folder := filepath.Join(root, e.Name())
		b, err := os.ReadFile(filepath.Join(folder, "agent.json"))
		if !e.IsDir() || os.IsNotExist(err) {
			continue
		}
		var a Agent
		if err == nil {
			err = json.Unmarshal(b, &a)
		}
		a.Name, a.Folder = e.Name(), folder
		if err == nil {
			err = a.valid()
		}
		if err != nil {
			a.Err = err.Error()
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (a Agent) valid() error {
	if a.Host == "" {
		return errors.New("agent.json needs a host: the machine it runs on")
	}
	if _, err := a.interval(); err != nil {
		return err
	}
	if a.Share != nil && a.Share.Page == "" {
		return errors.New("share needs a page: the name of the page whose state it shares")
	}
	if _, err := a.warmFor(); err != nil {
		return err
	}
	if !slices.Contains(agentOpens, a.Opens) {
		return errors.New(`opens is "page", "conversation" or left out (its page beside the conversation)`)
	}
	_, err := a.policy()
	return err
}

func (a Agent) policy() (startover.Policy, error) {
	p := startover.Default
	if a.Reset == nil {
		return p, nil
	}
	for _, d := range []struct {
		s   string
		dst *time.Duration
	}{{a.Reset.Quiet, &p.Quiet}, {a.Reset.CapQuiet, &p.CapQuiet}} {
		if d.s == "" {
			continue
		}
		v, err := time.ParseDuration(d.s)
		if err != nil {
			return p, fmt.Errorf("reset: %w", err)
		}
		*d.dst = v
	}
	p.Small, p.Cap = cmp.Or(a.Reset.Over, p.Small), cmp.Or(a.Reset.Cap, p.Cap)
	return p, nil
}

func (a Agent) label() string { return cmp.Or(a.Title, a.Name) }

func (a Agent) dir() string {
	d, err := expand(cmp.Or(a.Dir, a.Folder))
	if err != nil {
		return a.Folder
	}
	return d
}

func (a Agent) args() ([]string, error) {
	extra := append([]string(nil), a.Args...)
	brief, err := os.ReadFile(filepath.Join(a.Folder, "brief.md"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	extra = append(extra, "--append-system-prompt", a.standing()+"\n\n"+string(brief))
	return append(extra, folderConfig(a.Folder)...), nil
}

var folderConfigs = []struct{ flag, file string }{{"--settings", "settings.json"}, {"--mcp-config", "mcp.json"}}

// folderConfig is the settings.json and mcp.json a folder holds for the Claude that works in it.
func folderConfig(folder string) []string {
	var out []string
	for _, f := range folderConfigs {
		if p := filepath.Join(folder, f.file); exists(p) {
			out = append(out, f.flag, p)
		}
	}
	return out
}

// controlFiles are the files in its folder that say what it is and may do, read fresh each time it starts, and what
// its check runs on a schedule, outside any conversation.
func (a Agent) controlFiles(folder string) []string {
	out := []string{}
	for _, f := range []string{"agent.json", "brief.md", "settings.json", "mcp.json", "CLAUDE.md", ".claude/**"} {
		out = append(out, filepath.Join(folder, f))
	}
	if words := strings.Fields(a.Check); len(words) > 0 {
		script := words[0]
		if !filepath.IsAbs(script) {
			script = filepath.Join(folder, script)
		}
		out = append(out, filepath.Clean(script))
	}
	return out
}

func (a Agent) standing() string {
	return fmt.Sprintf(`You are the %s agent (%s%s in atc): one standing conversation the user comes back to. Your folder is %s.

- Messages reach you from the user, from your schedule and from other tools. One that is not from the user starts with a line in brackets saying where it came from.
- This conversation starts over now and then, with a handover note. Keep what must outlive it in notes.md in your folder, and read that file when a conversation starts. To start over yourself (the work moved on, the context is spent), use atc's start_over tool, or `+"`atc start-over`"+`: it happens once this turn ends, so finish your reply first.
- Park yourself (atc's park tool, or `+"`atc park`"+`) when your work with the user is done: nothing left for them to answer or look at. A parked agent leaves their list. When a wake-up turns up something for them, unpark (park with unpark) before you tell them; otherwise stay parked and keep it short.
- Show pages with atc show; they belong to you, not to one conversation.
- A message starting with `+history.KeepWarm+` only keeps your prompt cache from expiring: reply with just ok, use no tools, and do nothing else.`, a.label(), agentRef, a.Name, a.Folder)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// SeedAgents writes the starter agents when this machine has no agents folder yet, each on this machine and with no
// schedule, so they spend nothing until the user wakes one or gives it one. A folder that exists stays as it is.
func (s *Server) SeedAgents(starter fs.FS) error {
	if s.AgentsDir == "" {
		return nil
	}
	root, err := expand(s.AgentsDir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return fs.WalkDir(starter, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		dst := filepath.Join(root, p)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := fs.ReadFile(starter, p)
		if err != nil {
			return err
		}
		if d.Name() == "agent.json" {
			var fields map[string]any
			if err := json.Unmarshal(b, &fields); err != nil {
				return err
			}
			delete(fields, "every")
			delete(fields, "from")
			delete(fields, "check")
			fields["host"] = s.Host
			if b, err = json.MarshalIndent(fields, "", "  "); err != nil {
				return err
			}
			b = append(b, '\n')
		}
		mode := fs.FileMode(0o644)
		if strings.HasSuffix(p, ".sh") {
			mode = 0o755
		}
		return os.WriteFile(dst, b, mode)
	})
}

func (s *Server) agentList() []Agent { return loadAgents(s.AgentsDir) }

func (s *Server) onDemandAgents() map[string]bool {
	out := map[string]bool{}
	for _, a := range s.agentList() {
		if a.Every == "" {
			out[a.Name] = true
		}
	}
	return out
}

// agentHost is the machine an agent runs on, from its folder, which every machine sees.
func (s *Server) agentHost(name string) string {
	for _, a := range s.agentList() {
		if a.Name == name {
			return a.Host
		}
	}
	return ""
}

func (s *Server) agentNamed(name string) (Agent, bool) {
	for _, a := range s.agentList() {
		if a.Name == name && a.Host == s.Host && a.Err == "" {
			return a, true
		}
	}
	return Agent{}, false
}

func (s *Server) localAgents() []Agent {
	var out []Agent
	for _, a := range s.agentList() {
		if a.Host == s.Host && a.Err == "" {
			out = append(out, a)
		}
	}
	return out
}

func (s *Server) localAgent(ref string) bool {
	name, ok := strings.CutPrefix(ref, agentRef)
	_, found := s.agentNamed(name)
	return ok && found
}

// owner is who a session's pages belong to: its agent, so every conversation it has shows the
// same pages, or the session itself.
func (s *Server) owner(sid string) string {
	if sid == pages.Pinned {
		return sid
	}
	sid = s.fullID(sid)
	if a := s.M.Store.Get(sid).Agent; a != "" {
		return agentRef + a
	}
	return sid
}

var shortID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f-]*)?$`)

// fullID expands a short session id against everything atc still knows, not just what is live, so
// a link keeps working after its session has ended. Ambiguous or unknown refs come back unchanged.
func (s *Server) fullID(ref string) string {
	if len(ref) >= 36 || !shortID.MatchString(ref) {
		return ref
	}
	ids := map[string]bool{}
	add := func(id string) {
		if strings.HasPrefix(id, ref) {
			ids[id] = true
		}
	}
	for _, id := range s.Pages.Owners() {
		add(id)
	}
	for _, id := range s.M.Store.Find(func(id string, _ store.Meta) bool { return strings.HasPrefix(id, ref) }) {
		add(id)
	}
	for _, t := range s.M.Index.Scan() {
		add(t.SessionID)
	}
	if len(ids) != 1 {
		return ref
	}
	for id := range ids {
		ref = id
	}
	return ref
}

func (s *Server) keyLock(key string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keyMu == nil {
		s.keyMu = map[string]*sync.Mutex{}
	}
	if s.keyMu[key] == nil {
		s.keyMu[key] = &sync.Mutex{}
	}
	return s.keyMu[key]
}

// agentSession is the agent's current conversation: its newest one Claude still lists, never one
// that was continued in another, even when something outside atc brought it back.
func agentSession(live []sessions.Session, name string) *sessions.Session {
	var cur *sessions.Session
	for i, x := range live {
		if x.Agent == name && x.ContinuedAs == "" && (cur == nil || x.StartedAt.After(cur.StartedAt)) {
			cur = &live[i]
		}
	}
	return cur
}

func (s *Server) lastAgentTranscript(name string) (history.Transcript, bool) {
	var last history.Transcript
	for _, sid := range s.M.Store.Find(func(_ string, m store.Meta) bool { return m.Agent == name }) {
		if t, ok := s.M.Index.Find(sid); ok && t.Updated.After(last.Updated) {
			last = t
		}
	}
	return last, last.SessionID != ""
}

func (s *Server) hasTranscript(sid string) bool {
	_, ok := s.M.Index.Find(sid)
	return ok
}

func (s *Server) wakeAgent(ctx context.Context, a Agent, text string) (string, error) {
	mu := s.keyLock(a.Name)
	mu.Lock()
	defer mu.Unlock()
	return s.deliverAgent(ctx, a, text)
}

// deliverAgent types text into the agent's conversation: its running one, the last one resumed,
// or a new one. A message that lands mid-turn is queued by Claude Code for the turn's end.
func (s *Server) deliverAgent(ctx context.Context, a Agent, text string) (string, error) {
	if l := s.lineTo(a.Name); l != nil {
		return l.session(), s.linkSend(ctx, l, hub.Agent, text)
	}
	id, started, err := s.agentConversation(ctx, a, text)
	if err != nil || started {
		return id, err
	}
	return id, s.Term.Send(ctx, id, text)
}

// agentConversation brings up the agent's conversation, its running one or the last one resumed,
// and waits until it takes input; with none yet it starts one with prompt.
func (s *Server) agentConversation(ctx context.Context, a Agent, prompt string) (id string, started bool, err error) {
	live, err := s.M.Live(ctx)
	if err != nil {
		return "", false, err
	}
	cur := agentSession(live, a.Name)
	if cur != nil && cur.Attachable {
		return cur.ID, false, nil
	}
	sid := ""
	if cur != nil && s.hasTranscript(cur.SessionID) {
		sid = cur.SessionID
	} else if t, ok := s.lastAgentTranscript(a.Name); ok {
		sid = t.SessionID
	}
	if sid == "" {
		if prompt == "" {
			return "", false, fmt.Errorf("%s has no conversation yet", a.Name)
		}
		id, err := s.startAgent(ctx, a, prompt, true)
		return id, true, err
	}
	if id, err = s.resumeAgent(ctx, a, sid); err != nil {
		return "", false, err
	}
	return id, false, s.untilAttachable(ctx, id)
}

// agentResume is resuming one of an agent's conversations: always the agent's current one, so a
// report addressed to a conversation that started over reaches its successor instead of reviving it.
func (s *Server) agentResume(ctx context.Context, a Agent) (string, error) {
	mu := s.keyLock(a.Name)
	mu.Lock()
	defer mu.Unlock()
	id, _, err := s.agentConversation(ctx, a, "")
	return id, err
}

func (s *Server) startAgent(ctx context.Context, a Agent, prompt string, parked bool) (string, error) {
	args, err := a.args()
	if err != nil {
		return "", err
	}
	id, err := s.M.CLI.Start(ctx, a.Profile, a.dir(), a.Name, prompt, args...)
	if err == nil {
		s.tag(ctx, id, func(m *store.Meta) { m.Agent, m.Name, m.Parked = a.Name, a.label(), parked })
		log.Printf("agent %s: started %s", a.Name, id)
	}
	return id, err
}

func (s *Server) resumeAgent(ctx context.Context, a Agent, sid string) (string, error) {
	args, err := a.args()
	if err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	id, err := s.M.CLI.Resume(ctx, existingDir(a.dir(), home), sid, args...)
	if err != nil {
		return "", err
	}
	was := s.M.Store.Get(sid)
	s.superseded(sid, id)
	s.tag(ctx, id, func(m *store.Meta) { m.Agent, m.Name, m.Parked = a.Name, a.label(), was.Parked })
	log.Printf("agent %s: resumed %s as %s", a.Name, sid, id)
	return id, nil
}

func (s *Server) untilAttachable(ctx context.Context, id string) error {
	_, err := s.until(ctx, id, 30*time.Second, func(x sessions.Session) bool { return x.Attachable })
	return err
}

func (s *Server) until(ctx context.Context, id string, limit time.Duration, ok func(sessions.Session) bool) (sessions.Session, error) {
	end := time.Now().Add(limit)
	for {
		list, _ := s.M.Live(ctx)
		for _, x := range list {
			if x.ID == id && ok(x) {
				return x, nil
			}
		}
		if time.Now().After(end) {
			return sessions.Session{}, fmt.Errorf("%s: gave up after %s", id, limit)
		}
		select {
		case <-ctx.Done():
			return sessions.Session{}, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// unparkOnInput brings an agent back into the list when the user types to it: active work with
// them. Messages from other sessions and wake-ups leave it parked.
func (s *Server) unparkOnInput(ctx context.Context, id string) {
	agents, err := s.M.CLI.Agents(claude.MayReuse(ctx))
	if err != nil {
		return
	}
	for _, a := range agents {
		if m := s.M.Store.Get(a.SessionID); a.ID == id && m.Agent != "" && m.Parked {
			s.M.Store.Update(a.SessionID, func(m *store.Meta) { m.Parked = false })
		}
	}
}

func (s *Server) watchAgents() {
	for range time.Tick(time.Minute) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		live, err := s.M.Live(ctx)
		cancel()
		if err != nil {
			continue
		}
		s.dropRevenants(live)
		for _, a := range s.localAgents() {
			cur := agentSession(live, a.Name)
			if cur == nil || cur.State != sessions.YourTurn || !cur.Parked && s.Term.TypedSince(cur.ID, cur.Last()) {
				continue
			}
			p, _ := a.policy()
			due := p.Due
			if !cur.Parked {
				due = p.Settled
			}
			if why := due(time.Since(cur.Last()), cur.Context); why != "" && !strings.HasPrefix(s.lastPrompt(cur.SessionID), seedMark) {
				go func() {
					if err := s.resetAgent(context.Background(), a, why); err != nil {
						log.Printf("agent %s: start over: %v", a.Name, err)
					}
				}()
				continue
			}
			s.keepWarm(a, *cur)
		}
		s.keepSessionsWarm(live)
	}
}

// dropRevenants takes an agent's earlier conversation off Claude's list again once it runs: atc only
// resumes an agent's current one, so something else brought it back (a claude attach of a stopped
// session restarts it), and it would answer from old context.
func (s *Server) dropRevenants(live []sessions.Session) {
	for _, x := range live {
		if x.Agent == "" || x.ContinuedAs == "" || x.State != sessions.YourTurn {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := s.remove(ctx, x.ID)
		cancel()
		log.Printf("agent %s: took %s off the list, an earlier conversation (continued as %s) that came back outside atc: %v", x.Agent, x.ID, x.ContinuedAs, err)
	}
}

func (a Agent) warmFor() (time.Duration, error) {
	if a.KeepWarm == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(a.KeepWarm)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("keepWarm: a duration such as 6h, got %q", a.KeepWarm)
	}
	return d, nil
}

// keepWarm types a keep-warm prompt into an idle agent whose cache is about to expire, for up to its
// keepWarm after its last real turn. The turn is invisible to atc (history.KeepWarm) but for its tokens.
func (s *Server) keepWarm(a Agent, cur sessions.Session) {
	limit, _ := a.warmFor()
	if limit == 0 || !cur.Attachable || time.Since(cur.Last()) > limit || s.lineTo(a.Name) != nil {
		return
	}
	s.mu.Lock()
	cache, known := s.warmed[cur.SessionID]
	s.mu.Unlock()
	if !known {
		if ps := s.pingsSince(cur); len(ps) > 0 {
			cache = ps[len(ps)-1].At
		}
		s.mu.Lock()
		if s.warmed == nil {
			s.warmed = map[string]time.Time{}
		}
		s.warmed[cur.SessionID] = cache
		s.mu.Unlock()
	}
	if cache.Before(cur.Last()) {
		cache = cur.Last()
	}
	if time.Since(cache) < history.WarmEvery {
		return
	}
	mu := s.keyLock(a.Name)
	if !mu.TryLock() {
		return
	}
	go func() {
		defer mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.Term.Send(ctx, cur.ID, history.KeepWarmPrompt); err != nil {
			log.Printf("agent %s: keep warm: %v", a.Name, err)
			return
		}
		log.Printf("agent %s: keep warm (%s since its last turn)", a.Name, time.Since(cur.Last()).Round(time.Minute))
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.warmed == nil {
			s.warmed = map[string]time.Time{}
		}
		s.warmed[cur.SessionID] = time.Now()
	}()
}

// seedMark starts the first message of a conversation that started over; one with nothing after
// it has nothing to hand over, so it is not started over again.
const seedMark = "[atc: a new conversation"

var errAgentBusy = errors.New("the agent is busy; try again when its turn ends")

// lastPrompt is the prompt of the conversation's last turn: Claude Code's own last-prompt line can lag behind it.
func (s *Server) lastPrompt(sid string) string {
	t, ok := s.M.Index.Find(sid)
	if !ok {
		return ""
	}
	if turns, _, err := s.M.Index.Turns(t.Path); err == nil && len(turns) > 0 {
		return turns[len(turns)-1].Prompt
	}
	return t.LastPrompt
}

const handoverPrompt = "[atc: this conversation is about to start over] Write a handover note for your next conversation: " +
	"work in progress and who has it, promises made, open questions, preferences the user stated here, the last topic. " +
	"Put anything durable into notes.md first. Reply with the note only, short and plain."

// resetAgent starts the agent's conversation over: the current one writes a handover note, a new
// one starts with it (parked as the old one was), and the old one leaves Claude's list under a
// dated name, its transcript kept.
func (s *Server) resetAgent(ctx context.Context, a Agent, why string) error {
	mu := s.keyLock(a.Name)
	if !mu.TryLock() {
		return errAgentBusy
	}
	defer mu.Unlock()
	if s.lineTo(a.Name) != nil {
		return errAgentBusy
	}
	live, err := s.M.Live(ctx)
	if err != nil {
		return err
	}
	cur := agentSession(live, a.Name)
	if cur == nil {
		return errors.New("it has no conversation yet")
	}
	if cur.State == sessions.Working || cur.State == sessions.NeedsYou {
		return errAgentBusy
	}
	log.Printf("agent %s: start over (%s)", a.Name, why)
	parked, before := cur.Parked, ""
	if t, ok := s.M.Index.Find(cur.SessionID); ok {
		before = t.ReplyID
	}
	s.markLeaving(cur.ID, a)
	defer s.markLeaving(cur.ID, Agent{})
	id, err := s.deliverAgent(ctx, a, handoverPrompt)
	if err != nil {
		return err
	}
	var note string
	old, err := s.until(ctx, id, 10*time.Minute, func(x sessions.Session) bool {
		if x.State == sessions.Working {
			return false
		}
		t, ok := s.M.Index.Find(x.SessionID)
		if !ok || t.ReplyID == "" || t.ReplyID == before || !strings.HasPrefix(s.lastPrompt(x.SessionID), handoverPrompt[:40]) {
			return false
		}
		var rerr error
		note, rerr = history.Reply(t.Path, t.ReplyID)
		return rerr == nil
	})
	if err != nil {
		return fmt.Errorf("handover: %w", err)
	}
	note = strings.TrimSpace(note)
	if dir := filepath.Join(s.StateDir, "agents", a.Name); s.StateDir != "" && os.MkdirAll(dir, 0o755) == nil {
		os.WriteFile(filepath.Join(dir, time.Now().Format("20060102-150405")+"-"+old.SessionID[:min(8, len(old.SessionID))]+".md"), []byte(note+"\n"), 0o644)
	}
	ask := history.ReadNotes
	if !parked {
		ask = history.ReadNotesUp
	}
	seed := fmt.Sprintf(seedMark+"; the previous one (%s) left this handover note]\n\n%s\n\n%s", old.SessionID[:min(8, len(old.SessionID))], note, ask)
	if _, err := s.startAgent(ctx, a, seed, parked); err != nil {
		return err
	}
	for _, x := range live {
		if x.Agent == a.Name && x.ID != cur.ID && x.State != sessions.Working && x.State != sessions.NeedsYou {
			s.retireConversation(ctx, a, x)
		}
	}
	return s.retireConversation(ctx, a, old)
}

// retireConversation takes an agent's earlier conversation off Claude's list under a dated name,
// its transcript kept.
func (s *Server) retireConversation(ctx context.Context, a Agent, x sessions.Session) error {
	s.M.Store.Update(x.SessionID, func(m *store.Meta) { m.Name, m.Parked = a.label()+" "+x.StartedAt.Format("01-02 15:04"), false })
	err := s.remove(ctx, x.ID)
	if err != nil {
		log.Printf("agent %s: retire %s: %v", a.Name, x.ID, err)
	}
	return err
}

func (s *Server) markLeaving(id string, a Agent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.leaving == nil {
		s.leaving = map[string]Agent{}
	}
	if a.Name == "" {
		delete(s.leaving, id)
	} else {
		s.leaving[id] = a
	}
}

func (s *Server) startingOver(id string) (Agent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.leaving[id]
	return a, ok
}

func (s *Server) sendAfterStartOver(a Agent, text string, byUser bool) {
	ctx := context.Background()
	id, err := s.wakeAgent(ctx, a, text)
	if err != nil {
		log.Printf("agent %s: message after start over: %v", a.Name, err)
		return
	}
	log.Printf("agent %s: message sent during start over went to %s", a.Name, id)
	if byUser {
		s.unparkOnInput(ctx, id)
	}
}

func (s *Server) lastReset(name string) time.Time {
	ents, _ := os.ReadDir(filepath.Join(s.StateDir, "agents", name))
	var last time.Time
	for _, e := range ents {
		if i, err := e.Info(); err == nil && i.ModTime().After(last) {
			last = i.ModTime()
		}
	}
	return last
}

type AgentView struct {
	Agent
	Rule      startover.Policy `json:"rule"`
	Next      time.Time        `json:"next,omitzero"`
	LastReset time.Time        `json:"lastReset,omitzero"`
	Session   string           `json:"sessionId,omitempty"`
	ID        string           `json:"id,omitempty"`
	State     string           `json:"state,omitempty"`
	Parked    bool             `json:"parked,omitempty"`
	Context   int              `json:"context,omitempty"`
	Last      time.Time        `json:"last,omitzero"`
	Pages     []pages.Page     `json:"pages"`
	Badge     json.RawMessage  `json:"badge,omitempty"`
	Headline  string           `json:"headline,omitempty"`
	Home      bool             `json:"home,omitempty"`
}

func (s *Server) agents(w http.ResponseWriter, r *http.Request) {
	list := []AgentView{}
	live, _ := s.M.Live(r.Context())
	for _, a := range s.agentList() {
		if a.Host != s.Host && a.Err == "" {
			continue
		}
		v := AgentView{Agent: a, Next: s.nextWake(a.Name), LastReset: s.lastReset(a.Name), Pages: append([]pages.Page{}, s.pageURLs(s.Pages.Of(agentRef+a.Name))...)}
		v.Rule, _ = a.policy()
		if x := agentSession(live, a.Name); x != nil {
			v.Session, v.ID, v.State, v.Parked, v.Context, v.Last = x.SessionID, x.ID, x.State, x.Parked, x.Context, x.Last()
		} else if t, ok := s.lastAgentTranscript(a.Name); ok {
			v.Session, v.State, v.Parked, v.Context, v.Last = t.SessionID, sessions.Past, s.M.Store.Get(t.SessionID).Parked, t.Context, t.Updated
		}
		if v.Home = a.Host == s.Host && a.Err == "" && isHome(a.dir()); v.Home {
			v.Next = time.Time{}
		}
		for _, pg := range v.Pages {
			st := s.Pages.State(pg.Session, pg.Name)
			if v.Badge == nil {
				v.Badge = badge(st)
			}
			v.Headline = cmp.Or(v.Headline, headline(st))
		}
		list = append(list, v)
	}
	for _, l := range []*hubLink{s.hub, s.guests} {
		if a, ok := s.hubAgent(r.Context(), l); ok {
			list = append(list, a)
		}
	}
	gather(s, w, r, "/api/agents", list, func(a *AgentView, h string) { a.Host = cmp.Or(a.Host, h) })
}

// hubAgent is one of the hub's conversations (the assistant, the guests) as an agent: it keeps
// its own process and channels, and shares the reset rule.
func (s *Server) hubAgent(ctx context.Context, l *hubLink) (AgentView, bool) {
	if !l.live() {
		return AgentView{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	st, err := l.c.Status(ctx)
	if err != nil || st.Session == "" {
		return AgentView{}, false
	}
	look := map[string]Agent{hubName: {Title: "Assistant", Icon: "chat", Color: "violet"}, guestsName: {Title: "Guests", Icon: "people", Color: "teal"}}[l.name]
	v := AgentView{Agent: Agent{Name: l.name, Host: s.Host, Title: look.Title, Icon: look.Icon, Color: look.Color, Folder: st.Dir},
		Rule: st.Reset, LastReset: st.LastReset, Session: st.Session, ID: st.Session, State: sessions.YourTurn,
		Parked: s.M.Store.Get(st.Session).Parked, Context: st.Context, Last: time.Now().Add(-time.Duration(st.IdleS) * time.Second), Pages: []pages.Page{}}
	if len(st.Owners) > 0 || len(st.Pending) > 0 {
		v.State = sessions.Working
	}
	return v, true
}

// hubNamed is the hub conversation with this agent name while it is up.
func (s *Server) hubNamed(name string) *hubLink {
	for _, l := range s.links() {
		if l != nil && l.name == name && l.live() {
			return l
		}
	}
	return nil
}

// agentMessage wakes an agent, or the hub's conversation, with the request body: {"text": ...} or anything else as it came
// (a Grafana alert, a CI payload). With from=<source> it answers at once and delivers in the
// background, so a webhook never times out and retries. {"user": true} is the user writing from
// atc, which unparks it like typing into its conversation does.
func (s *Server) agentMessage(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 256<<10))
	var body struct {
		Text string
		User bool
	}
	text := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &body) == nil && body.Text != "" {
		text = body.Text
	}
	if l := s.hubNamed(r.PathValue("name")); l != nil {
		if text == "" {
			http.Error(w, "nothing to send", http.StatusBadRequest)
			return
		}
		if from := r.URL.Query().Get("from"); from != "" {
			text = "[message from " + from + "]\n" + text
		}
		s.done(w, l.session(), s.linkSend(r.Context(), l, hub.Agent, text))
		return
	}
	a, ok := s.agentNamed(r.PathValue("name"))
	if !ok {
		http.Error(w, "no agent named "+r.PathValue("name")+" on "+s.Host, http.StatusNotFound)
		return
	}
	text = cmp.Or(text, a.Prompt)
	if text == "" {
		http.Error(w, "nothing to send, and the agent has no prompt", http.StatusBadRequest)
		return
	}
	from := r.URL.Query().Get("from")
	if from == "" {
		id, err := s.wakeAgent(r.Context(), a, text)
		if err == nil && body.User {
			s.unparkOnInput(r.Context(), id)
		}
		s.done(w, id, err)
		return
	}
	text = "[message from " + from + "]\n" + text
	go func() {
		if _, err := s.wakeAgent(context.Background(), a, text); err != nil {
			log.Printf("agent %s: message from %s: %v", a.Name, from, err)
		}
		s.refresh()
	}()
	w.WriteHeader(http.StatusAccepted)
	reply(w, map[string]string{"ok": "delivering"})
}

func (s *Server) agentReset(w http.ResponseWriter, r *http.Request) {
	if l := s.hubNamed(r.PathValue("name")); l != nil && s.lineTo(l.name) == nil {
		s.done(w, l.session(), l.c.Reset(r.Context()))
		return
	}
	a, ok := s.agentNamed(r.PathValue("name"))
	if !ok {
		http.Error(w, "no agent named "+r.PathValue("name")+" on "+s.Host, http.StatusNotFound)
		return
	}
	by := cmp.Or(r.URL.Query().Get("by"), "asked")
	live, err := s.M.Live(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	cur := agentSession(live, a.Name)
	if cur == nil {
		http.Error(w, a.Name+" has no conversation yet", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	if cur.State == sessions.Working || cur.State == sessions.NeedsYou || s.lineTo(a.Name) != nil {
		s.queueReset(cur.SessionID, by)
		reply(w, map[string]any{"ok": "starts over when this turn ends", "queued": true})
		return
	}
	go s.resetOrQueue(a, cur.SessionID, by)
	reply(w, map[string]any{"ok": "starting over"})
}

// queueReset marks the agent's conversation to start over once its turn ends: an agent asking for it
// itself is always mid-turn.
func (s *Server) queueReset(sid, by string) {
	if err := s.M.Store.Update(sid, func(m *store.Meta) { m.ResetAfter = by }); err != nil {
		log.Printf("queue start over of %s: %v", sid, err)
		return
	}
	log.Printf("session %s starts over when its turn ends (%s)", sid, by)
}

func (s *Server) resetOrQueue(a Agent, sid, by string) {
	err := s.resetAgent(context.Background(), a, by)
	if errors.Is(err, errAgentBusy) {
		s.queueReset(sid, by)
	} else if err != nil {
		log.Printf("agent %s: start over: %v", a.Name, err)
	}
	s.refresh()
}

// resetFinished starts over the agents whose conversation was marked to, once its turn has ended.
func (s *Server) resetFinished(list []sessions.Session) {
	for _, x := range list {
		if x.State != sessions.YourTurn || x.Agent == "" || x.ContinuedAs != "" || cmp.Or(x.Host, s.Host) != s.Host {
			continue
		}
		by := s.M.Store.Get(x.SessionID).ResetAfter
		if by == "" {
			continue
		}
		a, ok := s.agentNamed(x.Agent)
		if err := s.M.Store.Update(x.SessionID, func(m *store.Meta) { m.ResetAfter = "" }); err != nil || !ok {
			continue
		}
		go s.resetOrQueue(a, x.SessionID, by)
	}
}

func headline(state json.RawMessage) string {
	var st struct{ Headline string }
	json.Unmarshal(state, &st)
	h := strings.TrimSpace(st.Headline)
	if r := []rune(h); len(r) > 160 {
		h = string(r[:159]) + "…"
	}
	return h
}

func badge(state json.RawMessage) json.RawMessage {
	var st struct{ Badge json.RawMessage }
	if json.Unmarshal(state, &st) != nil || st.Badge == nil {
		return nil
	}
	var v any
	json.Unmarshal(st.Badge, &v)
	switch x := v.(type) {
	case float64:
		return st.Badge
	case string:
		if x != "" && len([]rune(x)) <= 12 {
			return st.Badge
		}
	}
	return nil
}

// setAgentFields writes these keys into the agent's agent.json, leaving every other key as it was; an empty value removes its key.
func setAgentFields(a Agent, set map[string]string) error {
	file := filepath.Join(a.Folder, "agent.json")
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for key, value := range set {
		if value == "" {
			delete(fields, key)
		} else {
			fields[key], _ = json.Marshal(value)
		}
	}
	out, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(out, '\n'), 0o644)
}

var agentOpens = []string{"", "page", "conversation"}

// agentOpensSet sets what its conversation shows when opened (Agent.Opens).
func (s *Server) agentOpensSet(w http.ResponseWriter, r *http.Request) {
	a, ok := s.agentNamed(r.PathValue("name"))
	if !ok || a.Folder == "" {
		http.Error(w, "no such agent", http.StatusNotFound)
		return
	}
	var b struct{ Opens, Page string }
	if !decodeOr400(w, r, &b, `{opens: "" | "page" | "conversation", page}`, func() bool {
		return slices.Contains(agentOpens, b.Opens) && len(b.Page) <= 80 && !strings.ContainsAny(b.Page, "/\\")
	}) {
		return
	}
	s.prefMu.Lock()
	defer s.prefMu.Unlock()
	if err := setAgentFields(a, map[string]string{"opens": b.Opens, "openPage": b.Page}); err != nil {
		fail(w, err)
		return
	}
	reply(w, map[string]string{"opens": b.Opens, "page": b.Page})
}
