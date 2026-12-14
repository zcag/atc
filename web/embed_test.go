package web

import (
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"
)

func TestIndexAssetsEmbedded(t *testing.T) {
	index, err := fs.ReadFile(FS, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`(?:href|src)="([^":?#]+)"`).FindAllSubmatch(index, -1) {
		if _, err := fs.Stat(FS, string(m[1])); err != nil && string(m[1]) != "/" {
			t.Errorf("index.html links %s, which is not embedded", m[1])
		}
	}
}

func TestImportsEmbedded(t *testing.T) {
	imports := regexp.MustCompile(`(?m)^\s*(?:import|export)\b[^"'\n]*?from\s+["']\./([^"']+)["']|\bimport\(\s*["']\./([^"']+)["']\s*\)`)
	fs.WalkDir(FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".js" || strings.HasPrefix(p, "vendor/") {
			return err
		}
		src, _ := fs.ReadFile(FS, p)
		for _, m := range imports.FindAllSubmatch(src, -1) {
			dep := path.Join(path.Dir(p), string(m[1])+string(m[2]))
			if _, err := fs.Stat(FS, dep); err != nil {
				t.Errorf("%s imports %s, which is not embedded", p, dep)
			}
		}
		return nil
	})
}
