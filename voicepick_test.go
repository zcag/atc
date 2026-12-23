package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFoundVoiceSaysWhatItIsLike(t *testing.T) {
	var v foundVoice
	if err := json.Unmarshal([]byte(`{"id":"A1","name":"Ada - Calm ","own":false,"about":"Soft\n and slow.","gender":"female","age":"middle_aged","accent":null,"descriptive":"calm","use_case":"narrative_story","people":2446,"year":2650086,"week":943070,"rate":3.0}`), &v); err != nil {
		t.Fatal(err)
	}
	want := "A1  Ada - Calm\n  female, middle aged, calm, narrative story · added by 2446 people, 943k characters this week, 2.7M this year · costs 3x\n  Soft and slow."
	if got := v.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestFlagsGoOnEitherSideOfTheWords(t *testing.T) {
	fs := flags("voice")
	n := fs.Int("n", 1, "")
	if got := anywhere(fs, []string{"calm", "--n", "3", "soft"}); strings.Join(got, " ") != "calm soft" || *n != 3 {
		t.Errorf("got %v and %d", got, *n)
	}
}

func TestVoiceNowNamesAnID(t *testing.T) {
	v := langVoices{Current: "A1"}
	v.Picked.Name, v.Picked.With = "Ada", map[string]any{"model_id": "m"}
	if got := v.now(); got != `Ada (A1) with {"model_id":"m"}` {
		t.Error(got)
	}
}
