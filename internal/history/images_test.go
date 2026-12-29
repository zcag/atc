package history

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	img "image"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFitShrinksLargeImage(t *testing.T) {
	pic := img.NewRGBA(img.Rect(0, 0, 900, 900))
	rnd := rand.New(rand.NewSource(1))
	for i := range pic.Pix {
		pic.Pix[i] = byte(rnd.Intn(256))
	}
	var b bytes.Buffer
	png.Encode(&b, pic)
	if base64.StdEncoding.EncodedLen(b.Len()) <= maxImage {
		t.Fatalf("fixture too small: %d", b.Len())
	}
	if kind, got := fit("image/png", b.Bytes()); kind != "image/jpeg" || len(got) > maxImage {
		t.Fatalf("got %s, %d bytes", kind, len(got))
	}
	if kind, got := fit("image/png", []byte("tiny")); kind != "image/png" || string(got) != "tiny" {
		t.Fatalf("small image changed: %s %q", kind, got)
	}
}

// noise is a PNG too random to compress, so its base64 is longer than what lean keeps.
func noise(w, h int) []byte {
	pic := img.NewRGBA(img.Rect(0, 0, w, h))
	rand.New(rand.NewSource(1)).Read(pic.Pix)
	var b bytes.Buffer
	png.Encode(&b, pic)
	return b.Bytes()
}

func TestTranscriptNamesItsImages(t *testing.T) {
	big, small := noise(120, 80), noise(4, 3)
	pic := func(raw []byte) string {
		return `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + base64.StdEncoding.EncodeToString(raw) + `"}}`
	}
	lines := []string{
		`{"type":"user","message":{"content":[` + pic(small) + `,{"type":"text","text":"like this"}]}}`,
		`{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/a.png"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"shot"},` + pic(small) + `,` + pic(big) + `]}]},"toolUseResult":{"file":{"base64":"` + base64.StdEncoding.EncodeToString(big) + `"}}}`,
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	p, err := ReadRange(path, 0, 0)
	if err != nil || len(p.Messages) != 2 {
		t.Fatalf("%v %+v", err, p)
	}
	o := p.Messages[1].Out
	if len(p.Messages[0].Images) != 1 || o == nil || o.Text != "shot" || len(o.Images) != 2 {
		t.Fatalf("%+v", p.Messages)
	}
	if x := o.Images[1]; x.W != 120 || x.H != 80 {
		t.Fatalf("size %+v", x)
	}
	for _, c := range []struct {
		x    Image
		want []byte
	}{{p.Messages[0].Images[0], small}, {o.Images[0], small}, {o.Images[1], big}} {
		kind, got, err := ReadImage(path, strings.TrimPrefix(c.x.Src, "images/"))
		if err != nil || kind != "image/png" || !bytes.Equal(got, c.want) {
			t.Fatalf("%s: %v %s %d bytes, want %d", c.x.Src, err, kind, len(got), len(c.want))
		}
	}
	for _, ref := range []string{"0.1", "3.0", "-1.0", "99999999.0", "x"} {
		if _, _, err := ReadImage(path, ref); err == nil {
			t.Fatalf("%s opened something", ref)
		}
	}
	turns, _, err := New().Turns(path)
	if err != nil || len(turns) != 1 || turns[0].Images != 1 {
		t.Fatalf("%v %+v", err, turns)
	}
}

func TestLeanCutsOnlyImageData(t *testing.T) {
	long := strings.Repeat("A", imageHead+400)
	line := []byte(`{"a":{"data":"` + long + `"},"b":{"base64":"` + long + `"},"c":"say \"data\":\"` + long + `\"","d":{"data":"` + long + `\n"},"e":{"data":"x"}}`)
	var got, want map[string]any
	if err := json.Unmarshal(lean(line), &got); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(line, &want)
	want["a"], want["b"] = map[string]any{"data": long[:imageHead]}, map[string]any{"base64": long[:imageHead]}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("lean changed something other than image data")
	}
}
