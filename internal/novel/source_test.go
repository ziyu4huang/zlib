package novel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func exampleSource(t *testing.T) *Source {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "example-source.json"))
	if err != nil {
		t.Fatalf("example source: %v", err)
	}
	src, err := decodeSource(data, "example")
	if err != nil {
		t.Fatalf("decodeSource: %v", err)
	}
	return src
}

func TestExampleSourceDecodes(t *testing.T) {
	src := exampleSource(t)
	if src.ID != "example" || !src.Enabled {
		t.Errorf("id=%q enabled=%v", src.ID, src.Enabled)
	}
	if src.Host() != "novels.example" {
		t.Errorf("host=%q", src.Host())
	}
	if src.delay() != 1000 {
		t.Errorf("delay=%d", src.delay())
	}
	if !src.RuleToc.ChapterList.isSelector() {
		t.Error("chapterList is not a selector")
	}
	if src.SearchURL == nil || src.SearchURL.Method != "get" {
		t.Errorf("searchUrl=%+v", src.SearchURL)
	}
	if got, err := src.searchEncoding(); err != nil || got == nil {
		t.Errorf("searchEncoding=%v err=%v", got, err)
	}
}

// exampleSourceJSON returns the example file's raw bytes.
func exampleSourceJSON(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "example-source.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// patchedExampleSource decodes the example file, applies edit to the generic
// map, and re-encodes it, so a test can vary one field without marshaling a
// decoded Source (its parsed rules are not marshalable).
func patchedExampleSource(t *testing.T, edit func(map[string]any)) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(exampleSourceJSON(t), &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc)
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSourceValidation(t *testing.T) {
	t.Run("delay clamped", func(t *testing.T) {
		src := exampleSource(t)
		src.DelayMs = 5
		if src.delay() != 200 {
			t.Errorf("delay=%d want 200", src.delay())
		}
		src.DelayMs = 99999
		if src.delay() != 60000 {
			t.Errorf("delay=%d want 60000", src.delay())
		}
	})
	t.Run("rejects unknown legado fields", func(t *testing.T) {
		data := patchedExampleSource(t, func(doc map[string]any) {
			doc["ruleExplore"] = map[string]any{}
		})
		_, err := decodeSource(data, "x")
		if err == nil || !strings.Contains(err.Error(), "ruleExplore") {
			t.Errorf("err=%v want ruleExplore named", err)
		}
	})
	t.Run("rejects JS rule fields", func(t *testing.T) {
		data := patchedExampleSource(t, func(doc map[string]any) {
			doc["ruleContent"] = map[string]any{"content": "css:#content", "webJs": "String(x)"}
		})
		_, err := decodeSource(data, "x")
		if err == nil || !strings.Contains(err.Error(), "webJs") {
			t.Errorf("err=%v want webJs named", err)
		}
	})
	t.Run("rejects JavaScript placeholders", func(t *testing.T) {
		src := exampleSource(t)
		src.SearchURL.URL = "/search?q={{key.replace('a','b')}}"
		if err := src.validate(); err == nil || !strings.Contains(err.Error(), "key.replace") {
			t.Errorf("err=%v", err)
		}
	})
	t.Run("list rules must be selectors", func(t *testing.T) {
		src := exampleSource(t)
		if err := json.Unmarshal([]byte(`"css:#chapters li a@href"`), &src.RuleToc.ChapterList); err != nil {
			t.Fatal(err)
		}
		if err := src.validate(); err == nil || !strings.Contains(err.Error(), "single css: selector") {
			t.Errorf("err=%v", err)
		}
	})
	t.Run("missing required rules", func(t *testing.T) {
		src := exampleSource(t)
		src.RuleContent.Content.steps = nil
		if err := src.validate(); err == nil || !strings.Contains(err.Error(), "ruleContent.content") {
			t.Errorf("err=%v", err)
		}
	})
	t.Run("bad base URL", func(t *testing.T) {
		src := exampleSource(t)
		src.BookSourceURL = "ftp://novels.example"
		if err := src.validate(); err == nil || !strings.Contains(err.Error(), "bookSourceUrl") {
			t.Errorf("err=%v", err)
		}
	})
	t.Run("hosts must be bare", func(t *testing.T) {
		src := exampleSource(t)
		src.Hosts = []string{"https://cdn.example/x"}
		if err := src.validate(); err == nil || !strings.Contains(err.Error(), "hosts") {
			t.Errorf("err=%v", err)
		}
	})
}

func TestLoadAndFindSources(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "example.json"), exampleSourceJSON(t), 0o644); err != nil {
		t.Fatal(err)
	}
	// A non-source file and a broken source file shape the load behaviour.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not a source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSources(dir); err == nil || !strings.Contains(err.Error(), "broken.json") {
		t.Errorf("load err=%v want broken.json named", err)
	}
	os.Remove(filepath.Join(dir, "broken.json"))
	sources, err := LoadSources(dir)
	if err != nil || len(sources) != 1 {
		t.Fatalf("load=%v err=%v", sources, err)
	}
	got, err := FindSource(dir, "example")
	if err != nil || got.ID != "example" {
		t.Fatalf("find=%v err=%v", got, err)
	}
	if _, err := FindSource(dir, "missing"); err == nil {
		t.Error("missing source accepted")
	}
	if _, err := FindSource(dir, "../example"); err == nil {
		t.Error("path traversal accepted")
	}
	// A missing directory holds no sources, it is not an error.
	if sources, err := LoadSources(filepath.Join(dir, "nope")); err != nil || len(sources) != 0 {
		t.Errorf("missing dir: %v %v", sources, err)
	}
}

func TestSourceAllowsHost(t *testing.T) {
	src := exampleSource(t)
	if !src.allowsHost("novels.example") {
		t.Error("base host refused")
	}
	if src.allowsHost("evil.example") {
		t.Error("foreign host allowed")
	}
	src.Hosts = []string{"cdn.example"}
	if !src.allowsHost("CDN.example") {
		t.Error("host match is case sensitive")
	}
}
