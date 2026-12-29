package history

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	img "image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Image is a picture a transcript shows. Src names it under the conversation's own URL, as images/<ref>: ReadImage
// opens the ref, so a turn full of screenshots reads as fast as one without.
type Image struct {
	Src string `json:"src"`
	W   int    `json:"w,omitempty"`
	H   int    `json:"h,omitempty"`
}

// pictures numbers the images of the transcript line at off, in reading order. A reader gets refs from it; ReadImage
// walks the same line again and keeps the one it wants.
type pictures struct {
	off  int64
	n    int
	want int
	kind string
	data []byte
}

func (p *pictures) add(kind string, open func() io.ReadCloser) (Image, bool) {
	if p == nil || !strings.HasPrefix(kind, "image/") {
		return Image{}, false
	}
	r := open()
	if r == nil {
		return Image{}, false
	}
	defer r.Close()
	x := Image{Src: fmt.Sprintf("images/%d.%d", p.off, p.n)}
	if p.want < 0 {
		if c, _, err := img.DecodeConfig(r); err == nil {
			x.W, x.H = c.Width, c.Height
		}
	} else if p.want == p.n {
		p.kind = kind
		p.data, _ = io.ReadAll(r)
	}
	p.n++
	return x, true
}

func (p *pictures) block(b block) (Image, bool) {
	if b.Type != "image" || b.Source == nil || b.Source.Type != "base64" {
		return Image{}, false
	}
	return p.add(b.Source.MediaType, func() io.ReadCloser {
		return io.NopCloser(base64.NewDecoder(base64.StdEncoding, strings.NewReader(b.Source.Data)))
	})
}

func (p *pictures) file(kind, path string) (Image, bool) {
	return p.add(kind, func() io.ReadCloser {
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() || st.Size() > maxSentImage {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		return f
	})
}

var errNoImage = errors.New("that image is not in the transcript")

func ReadImage(path, ref string) (kind string, data []byte, err error) {
	var off int64
	var n int
	if _, err := fmt.Sscanf(ref, "%d.%d", &off, &n); err != nil || off < 0 || n < 0 {
		return "", nil, errNoImage
	}
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	if before := []byte{'\n'}; off > 0 {
		if f.ReadAt(before, off-1); before[0] != '\n' {
			return "", nil, errNoImage
		}
	}
	f.Seek(off, io.SeekStart)
	line, _ := bufio.NewReaderSize(f, 1<<20).ReadBytes('\n')
	var m rawMsg
	if json.Unmarshal(line, &m) != nil {
		return "", nil, errNoImage
	}
	p := &pictures{off: off, want: n}
	if blocks := toolResults(m); blocks != nil {
		for _, b := range blocks {
			output(b, m.ToolUseResult, p)
		}
	} else {
		convert(m, p)
	}
	if len(p.data) == 0 {
		return "", nil, errNoImage
	}
	kind, data = fit(p.kind, p.data)
	return kind, data, nil
}

// fit re-encodes an image over maxImage as a JPEG, halved until it fits, so a large screenshot loads quickly on a phone.
func fit(kind string, raw []byte) (string, []byte) {
	if len(raw) <= maxImage {
		return kind, raw
	}
	pic, _, err := img.Decode(bytes.NewReader(raw))
	if err != nil {
		return kind, raw
	}
	for pic.Bounds().Dx() >= 64 {
		var b bytes.Buffer
		if jpeg.Encode(&b, pic, &jpeg.Options{Quality: 82}) != nil {
			break
		}
		if b.Len() <= maxImage {
			return "image/jpeg", b.Bytes()
		}
		r := pic.Bounds()
		half := img.NewRGBA(img.Rect(0, 0, r.Dx()/2, r.Dy()/2))
		draw.ApproxBiLinear.Scale(half, half.Bounds(), pic, r, draw.Src, nil)
		pic = half
	}
	return kind, raw
}

// imageHead is how much of an image's base64 lean leaves: enough to read its size from. A multiple of 4, so it decodes.
const imageHead = 16 << 10

// lean cuts the base64 in a transcript line down to its first imageHead characters. Each image is in its line twice, and
// decoding all of it as JSON is most of what reading a transcript costs.
func lean(line []byte) []byte {
	if len(line) <= imageHead {
		return line
	}
	var out []byte
	rest := line
	for {
		i, key := nextImage(rest)
		if i < 0 {
			break
		}
		i += len(key)
		n := bytes.IndexByte(rest[i:], '"')
		if n < 0 {
			break
		}
		if n > imageHead && bytes.IndexByte(rest[i:i+n], '\\') < 0 {
			out = append(out, rest[:i+imageHead]...)
		} else {
			out = append(out, rest[:i+n]...)
		}
		rest = rest[i+n:]
	}
	if out == nil {
		return line
	}
	return append(out, rest...)
}

var imageKeys = [][]byte{[]byte(`"data":"`), []byte(`"base64":"`)}

func nextImage(b []byte) (int, []byte) {
	at, key := -1, []byte(nil)
	for _, k := range imageKeys {
		if i := bytes.Index(b, k); i >= 0 && (at < 0 || i < at) {
			at, key = i, k
		}
	}
	return at, key
}
