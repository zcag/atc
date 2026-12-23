package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type foundVoice struct {
	ID, Name, About, Preview                  string
	Gender, Age, Accent, Descriptive, UseCase string
	Own                                       bool
	People, Year, Week                        int
	Rate                                      float64
}

func (v *foundVoice) UnmarshalJSON(b []byte) error {
	type plain foundVoice
	return json.Unmarshal(bytes.Replace(b, []byte(`"use_case":`), []byte(`"useCase":`), 1), (*plain)(v))
}

type langVoices struct {
	Voices  []string `json:"voices"`
	Current string   `json:"current"`
	Picked  struct {
		Name string         `json:"name"`
		With map[string]any `json:"with"`
	} `json:"picked"`
}

func (l langVoices) now() string {
	s := cmp.Or(l.Current, "the engine's default")
	if l.Picked.Name != "" && l.Picked.Name != l.Current {
		s = l.Picked.Name + " (" + l.Current + ")"
	}
	if len(l.Picked.With) > 0 {
		b, _ := json.Marshal(l.Picked.With)
		s += " with " + string(b)
	}
	return s
}

// voiceAPI asks the voice engine directly, so picking a voice works on the machine that runs the calls without a login.
func voiceAPI(method, path string, body, out any) error {
	var b io.Reader
	if body != nil {
		j, _ := json.Marshal(body)
		b = bytes.NewReader(j)
	}
	req, err := http.NewRequest(method, voicePicker(readEnvFile(voiceEnvPath()))+path, b)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 40 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("the voice engine is not reachable on this machine: %w", err)
	}
	defer resp.Body.Close()
	said, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s", strings.TrimSpace(string(said)))
	}
	return json.Unmarshal(said, out)
}

// anywhere parses flags on either side of the words, and returns the words.
func anywhere(fs *flag.FlagSet, args []string) (words []string) {
	for fs.Parse(args); fs.NArg() > 0; fs.Parse(args) {
		words, args = append(words, fs.Arg(0)), fs.Args()[1:]
	}
	return words
}

func voiceFind(args []string) error {
	fs := flags("voice")
	q := url.Values{}
	for name, param := range map[string]string{"lang": "lang", "gender": "gender", "age": "age", "accent": "accent", "style": "style", "for": "use_cases"} {
		fs.Func(name, "", func(v string) error { q.Set(param, v); return nil })
	}
	sorts := map[string]string{"trending": "trending", "used": "usage_character_count_1y", "people": "cloned_by_count", "new": "created_date"}
	fs.Func("sort", "", func(v string) error {
		if sorts[v] == "" {
			return fmt.Errorf("trending, used, people or new")
		}
		q.Set("sort", sorts[v])
		return nil
	})
	n := fs.Int("n", 10, "")
	asJSON := fs.Bool("json", false, "")
	q.Set("q", strings.Join(anywhere(fs, args), " "))
	var raw json.RawMessage
	if err := voiceAPI("GET", "/api/voices/find?"+q.Encode(), nil, &raw); err != nil {
		return err
	}
	if *asJSON {
		fmt.Println(string(raw))
		return nil
	}
	var found []foundVoice
	if err := json.Unmarshal(raw, &found); err != nil {
		return err
	}
	if len(found) == 0 {
		fmt.Println("None. Fewer or other words may find some; most voices are described in English.")
	}
	for _, v := range found[:min(len(found), *n)] {
		fmt.Println(v)
	}
	return nil
}

func (v foundVoice) String() string {
	facts := slices.DeleteFunc([]string{v.Gender, v.Age, v.Accent, v.Descriptive, v.UseCase}, func(s string) bool { return strings.TrimSpace(s) == "" })
	line := strings.ReplaceAll(strings.Join(facts, ", "), "_", " ")
	if v.Own {
		line = strings.TrimSuffix("the account's own, "+line, ", ")
	} else {
		line += fmt.Sprintf(" · added by %d people, %s characters this week, %s this year", v.People, short(v.Week), short(v.Year))
	}
	if v.Rate > 1 {
		line += fmt.Sprintf(" · costs %gx", v.Rate)
	}
	out := fmt.Sprintf("%s  %s\n  %s", v.ID, strings.TrimSpace(v.Name), line)
	if about := strings.Join(strings.Fields(v.About), " "); about != "" {
		out += "\n  " + about
	}
	return out
}

func short(n int) string {
	switch {
	case n >= 1e6:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.0fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

func voiceUse(args []string) error {
	fs := flags("voice")
	lang := fs.String("lang", "", "")
	with := fs.String("with", "", "")
	words := anywhere(fs, args)
	now := map[string]langVoices{}
	if len(words) == 0 {
		if err := voiceAPI("GET", "/api/voices", nil, &now); err != nil {
			return err
		}
		for l, v := range now {
			fmt.Printf("%s: %s\n  by name: %s\n", l, v.now(), strings.Join(v.Voices, ", "))
		}
		return nil
	}
	if len(words) > 1 {
		return usageErr("voice")
	}
	ask := map[string]any{"lang": *lang, "voice": words[0]}
	if *with != "" {
		var fields map[string]any
		if err := json.Unmarshal([]byte(*with), &fields); err != nil {
			return fmt.Errorf("--with takes a JSON object of ElevenLabs request fields: %w", err)
		}
		ask["with"] = fields
	}
	if err := voiceAPI("POST", "/api/voices", ask, &now); err != nil {
		return err
	}
	for l, v := range now {
		if v.Current == words[0] && (*lang == "" || *lang == l) {
			fmt.Printf("%s: %s, from the next sentence said on a call.\n", l, v.now())
		}
	}
	return nil
}
