package history

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Transcript struct {
	SessionID      string    `json:"sessionId"`
	Path           string    `json:"-"`
	Cwd            string    `json:"cwd"`
	StartCwd       string    `json:"startCwd"`
	Origin         string    `json:"-"`
	Title          string    `json:"title"`
	AITitle        string    `json:"aiTitle"`
	AgentName      string    `json:"agentName"`
	LastPrompt     string    `json:"lastPrompt"`
	LastFrom       string    `json:"lastFrom,omitempty"`
	Branch         string    `json:"branch"`
	Model          string    `json:"model"`
	PermissionMode string    `json:"permissionMode"`
	PromptAt       time.Time `json:"promptAt,omitzero"`
	// AskedAt is when the user last wrote to the session, until a turn after the answer starts from anyone else.
	AskedAt   time.Time `json:"askedAt,omitzero"`
	heard     bool
	Activity  string `json:"activity,omitempty"`
	LastReply string `json:"lastReply,omitempty"`
	Preview   string `json:"preview,omitempty"`
	ReplyID   string `json:"replyId,omitempty"`
	Pending   string `json:"pending,omitempty"`
	pendingID string
	Ended     bool `json:"ended,omitempty"`
	warmID    string
	Harness   string    `json:"harness,omitempty"`
	Context   int       `json:"context"`
	Updated   time.Time `json:"updated"`
	Size      int64     `json:"size"`
	modTime   time.Time
}

type entry struct {
	Type           string    `json:"type"`
	Subtype        string    `json:"subtype"`
	Cwd            string    `json:"cwd"`
	GitBranch      string    `json:"gitBranch"`
	Timestamp      time.Time `json:"timestamp"`
	AITitle        string    `json:"aiTitle"`
	CustomTitle    string    `json:"customTitle"`
	AgentName      string    `json:"agentName"`
	LastPrompt     string    `json:"lastPrompt"`
	PermissionMode string    `json:"permissionMode"`
	PromptID       string    `json:"promptId"`
	UUID           string    `json:"uuid"`
	IsSidechain    bool      `json:"isSidechain"`
	IsMeta         bool      `json:"isMeta"`
	Compact        struct {
		PostTokens int `json:"postTokens"`
	} `json:"compactMetadata"`
	Message struct {
		Content json.RawMessage `json:"content"`
		Model   string          `json:"model"`
		Usage   struct {
			Input       int `json:"input_tokens"`
			CacheRead   int `json:"cache_read_input_tokens"`
			CacheCreate int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type Index struct {
	Roots []string
	Forks func() map[string]string
	Price func(model string, u Usage) float64
	mu    sync.Mutex
	turns map[string]*turnCache
	waits map[string]*waitCache
	cache map[string]*Transcript
}

func New(roots ...string) *Index { return &Index{Roots: roots, cache: map[string]*Transcript{}} }

// known is the transcript of sid among those a Scan already found, looking only at its own file.
func (x *Index) known(sid string) (Transcript, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	var got Transcript
	for p := range x.cache {
		if strings.TrimSuffix(filepath.Base(p), ".jsonl") != sid {
			continue
		}
		if st, err := os.Stat(p); err == nil {
			if t := x.fresh(p, st); t.Cwd != "" && (got.Path == "" || t.Updated.After(got.Updated)) {
				got = *t
			}
		}
	}
	return got, got.Path != ""
}

func (x *Index) fresh(p string, st os.FileInfo) *Transcript {
	t := x.cache[p]
	if t == nil || t.Size != st.Size() || !t.modTime.Equal(st.ModTime()) {
		t = read(p, st, t)
		x.cache[p] = t
	}
	return t
}

func (x *Index) Scan() []Transcript {
	var paths []string
	for _, root := range x.Roots {
		m, _ := filepath.Glob(filepath.Join(root, "*", "*.jsonl"))
		paths = append(paths, m...)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	seen := map[string]bool{}
	out := make([]Transcript, 0, len(paths))
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		seen[p] = true
		if t := x.fresh(p, st); t.Cwd != "" {
			out = append(out, *t)
		}
	}
	for p := range x.cache {
		if !seen[p] {
			delete(x.cache, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out
}

// read takes the end of a transcript, at least what was added since was, the earlier reading of it. A prompt further
// back is worth a longer look only while the session may still be answering it.
func read(path string, st os.FileInfo, was *Transcript) *Transcript {
	t := &Transcript{
		SessionID: strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		Path:      path, Size: st.Size(), modTime: st.ModTime(),
	}
	t.StartCwd, t.Origin = head(path)
	grown := int64(0)
	if was != nil && st.Size() > was.Size {
		grown = st.Size() - was.Size + 64<<10
		t.AskedAt, t.Ended = was.AskedAt, was.Ended
	}
	recent := was == nil && time.Since(st.ModTime()) < time.Hour
	for _, n := range []int64{64 << 10, 1 << 20, 4 << 20, 64 << 20} {
		if n > 4<<20 && (t.heard || !recent) {
			break
		}
		n = max(n, min(grown, 4<<20))
		parseTail(path, n, t)
		if t.Title != "" && !t.PromptAt.IsZero() && t.Context > 0 && (t.heard || !recent) || n >= st.Size() {
			break
		}
	}
	if t.Updated.IsZero() {
		t.Updated = st.ModTime()
	}
	return t
}

func parseTail(path string, n int64, t *Transcript) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if st, _ := f.Stat(); st.Size() > n {
		f.Seek(-n, io.SeekEnd)
	}
	r := bufio.NewReaderSize(f, 1<<20)
	if n < t.Size {
		r.ReadBytes('\n')
	}
	var custom string
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && bytes.HasPrefix(line, []byte("{")) {
			var e entry
			if json.Unmarshal(line, &e) == nil {
				apply(t, &e, &custom)
			}
		}
		if err != nil {
			break
		}
	}
	t.Title = first(custom, t.AITitle)
}

func head(path string) (cwd, origin string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 256<<10))
	sc.Buffer(make([]byte, 64<<10), 256<<10)
	for sc.Scan() {
		var e struct {
			Cwd  string `json:"cwd"`
			UUID string `json:"uuid"`
		}
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			origin = cmp.Or(origin, e.UUID)
			if cwd = cmp.Or(cwd, e.Cwd); cwd != "" && origin != "" {
				break
			}
		}
	}
	return cwd, origin
}

func apply(t *Transcript, e *entry, custom *string) {
	if e.Type == "user" && !e.IsSidechain {
		t.warmID, _ = WarmStep(t.warmID, e.PromptID, e.Message.Content)
	}
	if t.warmID != "" || e.Type == "last-prompt" && IsKeepWarm(e.LastPrompt) {
		return
	}
	if e.Timestamp.After(t.Updated) && e.Type != "api-request" {
		t.Updated = e.Timestamp
	}
	switch e.Type {
	case "ai-title":
		t.AITitle = e.AITitle
	case "custom-title":
		*custom = e.CustomTitle
	case "agent-name":
		t.AgentName = e.AgentName
	case "last-prompt":
		sd := envelope(e.LastPrompt)
		t.LastPrompt, t.LastFrom = sd.body, ""
		if sd.via != nil {
			t.LastFrom = viaName(sd.via)
		}
	case "permission-mode":
		t.PermissionMode = e.PermissionMode
	case "system":
		if e.Subtype == "compact_boundary" && !e.IsSidechain && e.Compact.PostTokens > 0 {
			t.Context = e.Compact.PostTokens
		}
		if e.Subtype == "turn_duration" && !e.IsSidechain {
			t.Ended = true
		}
	case "user":
		if !e.IsSidechain && !e.IsMeta {
			t.hear(promptText(e.Message.Content), e.Timestamp)
		}
		t.Ended = false
		if e.PromptID != "" && !e.Timestamp.IsZero() {
			t.PromptAt, t.Activity, t.Pending, t.pendingID = e.Timestamp, "", "", ""
		}
		var blocks []block
		if t.pendingID != "" && json.Unmarshal(e.Message.Content, &blocks) == nil {
			for _, b := range blocks {
				if b.Type == "tool_result" && b.ToolUseID == t.pendingID {
					t.Pending, t.pendingID = "", ""
				}
			}
		}
	case "assistant":
		t.Ended = t.Ended && e.IsSidechain
		var blocks []block
		if !e.IsSidechain && json.Unmarshal(e.Message.Content, &blocks) == nil {
			for _, b := range blocks {
				switch {
				case b.Type == "tool_use":
					t.Activity = strings.TrimSpace(b.Name + "  " + Detail(b.Input))
					t.Pending, t.pendingID = t.Activity, b.ID
				case b.Type == "text" && strings.TrimSpace(b.Text) != "":
					t.Activity, t.LastReply, t.ReplyID = "", clip(strings.Join(strings.Fields(b.Text), " "), 300), e.UUID
					t.Preview = replyPreview(b.Text)
				}
			}
		}
		if e.Message.Model != "" && e.Message.Model != "<synthetic>" {
			t.Model = e.Message.Model
		}
		if u := e.Message.Usage; u.Input+u.CacheRead+u.CacheCreate > 0 {
			t.Context = u.Input + u.CacheRead + u.CacheCreate
		}
	}
	if e.Cwd != "" {
		t.Cwd = e.Cwd
	}
	if e.GitBranch != "" {
		t.Branch = e.GitBranch
	}
}

// hear takes in a user turn: the user's own words are a question to answer, and anyone else's end the last one if
// it was answered. A background task's news and the like belong to the turn before them.
func (t *Transcript) hear(text string, at time.Time) {
	if strings.TrimSpace(text) == "" || IsNoise(text) {
		return
	}
	if _, ok := event(text, at); ok {
		return
	}
	t.heard = true
	if FromUser(text) {
		t.AskedAt = at
	} else if t.Ended {
		t.AskedAt = time.Time{}
	}
}

// FromUser says a prompt is the user's own words, not another session's, a schedule's or atc's.
func FromUser(text string) bool {
	sd := envelope(text)
	return sd.via == nil && sd.kind == "" && !IsKeepWarm(text)
}

// replyPreview is a reply as one line of prose for a list: code, tables and rules say nothing there, so they go. LastReply
// stays the reply's own words, since it is matched against the reply itself.
func replyPreview(text string) string {
	var kept []string
	fence := ""
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		switch {
		case strings.HasPrefix(t, "```"):
			fence = "```"
		case strings.HasPrefix(t, "~~~"):
			fence = "~~~"
		case strings.HasPrefix(t, "|"), strings.Trim(t, "-*_ ") == "" && t != "":
		case strings.HasPrefix(t, "#"):
			head := strings.TrimLeft(t, "# ")
			if !strings.HasSuffix(head, ":") && !strings.HasSuffix(head, ".") {
				head += ":"
			}
			kept = append(kept, head)
		default:
			kept = append(kept, strings.TrimLeft(t, "> "))
		}
	}
	return clip(strings.Join(strings.Fields(strings.Join(kept, " ")), " "), 300)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func first(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
