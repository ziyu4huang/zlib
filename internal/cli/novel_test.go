package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// resetFlags clears a command's flag values between ExecuteC calls: cobra
// keeps the values of a shared command across runs, so an earlier test's
// --source would leak into the next.
func resetFlags(t *testing.T, cmds ...*cobra.Command) {
	t.Helper()
	t.Cleanup(func() {
		for _, cmd := range cmds {
			cmd.Flags().VisitAll(func(f *pflag.Flag) {
				f.Changed = false
				_ = f.Value.Set(f.DefValue)
			})
		}
	})
}

// withNovelSite installs an example book source pointed at a small test site
// and returns the site's URL.
func withNovelSite(t *testing.T) string {
	t.Helper()
	resetFlags(t, novelSearchCmd, novelDownloadCmd)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	mux := http.NewServeMux()
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("q"); got != "\xb0\xae" { // 爱 in GBK
			http.Error(w, "bad keyword encoding", http.StatusBadRequest)
			return
		}
		t.Log("search hit")
		_, _ = w.Write([]byte(`<html><body>
			<div class="result-item"><h3><a href="/book/1">Love Story</a></h3>
			<span class="author">Ann</span><div class="intro">A tale.</div></div>
		</body></html>`))
	})
	mux.HandleFunc("/book/1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><div id="info"><h1>Love Story</h1>
			<span class="author">Ann Author</span></div><div id="intro">A tale.</div>
			<a id="toc-link" href="/toc">Chapters</a></body></html>`))
	})
	mux.HandleFunc("/toc", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><div id="chapters">
			<li><a href="/ch1">Chapter 1</a></li>
			<li><a href="/ch2">Chapter 2</a></li>
		</div></body></html>`))
	})
	for _, ch := range []struct{ path, text string }{{"/ch1", "Text one"}, {"/ch2", "Text two"}} {
		text := ch.text
		mux.HandleFunc(ch.path, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<html><body><div id="content"><div class="ad">BUY</div><p>` + text + `</p><p>Second.</p></div></body></html>`))
		})
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// Install the example source bound to the test site, at a quick delay.
	src, err := os.ReadFile(filepath.Join("..", "novel", "testdata", "example-source.json"))
	if err != nil {
		t.Fatal(err)
	}
	installed := strings.ReplaceAll(string(src), "https://novels.example", server.URL)
	installed = strings.ReplaceAll(installed, `"delayMs": 1000`, `"delayMs": 200`)
	dir := filepath.Join(home, ".config", "zlib", "novel")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "example.json"), []byte(installed), 0o644); err != nil {
		t.Fatal(err)
	}
	return server.URL
}

func TestNovelSearchCommandJSON(t *testing.T) {
	url := withNovelSite(t)
	out, err := executeRootForTest(t, "novel", "search", "\u7231", "--source", "example", "--json")
	if err != nil {
		t.Fatalf("search: %v\n%s", err, out)
	}
	var doc novelSearchResult
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if doc.Query != "\u7231" || len(doc.Results) != 1 {
		t.Fatalf("doc=%+v", doc)
	}
	hit := doc.Results[0]
	if hit.Source != "example" || hit.Title != "Love Story" || hit.URL != url+"/book/1" {
		t.Errorf("hit=%+v", hit)
	}
}

func TestNovelDownloadCommandJSON(t *testing.T) {
	url := withNovelSite(t)
	outDir := t.TempDir()
	out, err := executeRootForTest(t, "novel", "download", url+"/book/1",
		"--source", "example", "--dir", outDir, "--json")
	if err != nil {
		t.Fatalf("download: %v\n%s", err, out)
	}
	var doc novelDownloadResult
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if !doc.Complete || doc.ChaptersDone != 2 || doc.ChaptersTotal != 2 {
		t.Errorf("doc=%+v", doc)
	}
	if doc.Title != "Love Story" || doc.Author != "Ann Author" || doc.Format != "epub" {
		t.Errorf("doc metadata=%+v", doc)
	}
	if !strings.HasSuffix(doc.Path, ".epub") {
		t.Errorf("path=%q", doc.Path)
	}
	if _, err := os.Stat(doc.Path); err != nil {
		t.Errorf("file: %v", err)
	}
	// The work directory is cleaned up on completion.
	if _, err := os.Stat(filepath.Join(outDir, doc.Title+".novelpart")); !os.IsNotExist(err) {
		t.Errorf("work dir survived: %v", err)
	}
}

func TestNovelDownloadRequiresSource(t *testing.T) {
	withNovelSite(t)
	out, err := executeRootForTest(t, "novel", "download", "https://novels.example/book/1")
	if err == nil {
		t.Fatalf("expected a usage error, got %s", out)
	}
	if code := exitCode(err); code != exitUsage {
		t.Errorf("exit=%d want %d for %q (%T)", code, exitUsage, err, err)
	}
}

func TestNovelSourceValidateCommand(t *testing.T) {
	withNovelSite(t)
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{"bookSourceUrl":"https://x.example"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := executeRootForTest(t, "novel", "source", "validate", bad)
	if err == nil {
		t.Fatalf("expected an error, got %s", out)
	}
	if !strings.Contains(err.Error(), "bookSourceName") {
		t.Errorf("err=%v want the missing field named", err)
	}
}
