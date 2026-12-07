package novel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/heartleo/zlib/internal/ebookmeta"
)

// testSite serves a small fixed site shaped like the example source expects.
type testSite struct {
	server *httptest.Server
	source *Source
	// badAttempts counts fetches of the intentionally broken chapters.
	badAttempts int
}

func newTestSite(t *testing.T, mutate func(*Source)) *testSite {
	t.Helper()
	mux := http.NewServeMux()
	site := &testSite{}
	site.server = httptest.NewServer(mux)
	t.Cleanup(site.server.Close)

	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		// The example source declares GBK: the keyword arrives GBK-encoded.
		if got := r.URL.Query().Get("q"); got != "\xb0\xae" { // 爱 in GBK
			http.Error(w, "bad keyword encoding", http.StatusBadRequest)
			return
		}
		if r.URL.Query().Get("page") != "1" {
			http.Error(w, "bad page", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `<html><body>
			<div class="result-item"><h3><a href="/book/1">Love Story</a></h3>
			  <span class="author">Ann</span><div class="intro">A tale.</div>
			  <span class="latest"><a href="/ch6">Chapter 6</a></span></div>
			<div class="result-item"><h3><a href="/book/2">Other Book</a></h3></div>
			<div class="result-item"><h3><a href="https://evil.example/book">Ad Book</a></h3></div>
		</body></html>`)
	})
	mux.HandleFunc("/book/1", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body>
			<div id="info"><h1>Love Story</h1><span class="author">Ann Author</span></div>
			<div id="intro">A tale of two hearts.</div>
			<a id="toc-link" href="/toc">Chapters</a>
		</body></html>`)
	})
	mux.HandleFunc("/toc", func(w http.ResponseWriter, r *http.Request) {
		// A latest-chapters teaser above the full list: the duplicates must
		// not scramble the order.
		fmt.Fprint(w, `<html><body><div id="latest">
			<li><a href="/ch6">Chapter 6</a></li><li><a href="/ch5">Chapter 5</a></li>
		</div>
		<div id="chapters">
			<li><a href="/ch1">Chapter 1</a></li>
			<li><a href="/ch2">Chapter 2</a></li>
			<li><a href="/ch3">Chapter 3</a></li>
			<li><a href="/ch4">Chapter 4</a></li>
			<li><a href="/ch5">Chapter 5</a></li>
			<li><a href="/ch6">Chapter 6</a></li>
		</div>
		<a class="next" href="/toc2">Next page</a>
		</body></html>`)
	})
	mux.HandleFunc("/toc2", func(w http.ResponseWriter, r *http.Request) {
		// The next TOC page links back to the first: the cycle guard stops.
		fmt.Fprint(w, `<html><body><div id="chapters"><li><a href="/ch7">Chapter 7</a></li></div>
		<a class="next" href="/toc">First page</a></body></html>`)
	})
	content := func(text string) string {
		return `<html><body><div id="content"><div class="ad">BUY NOW</div>` +
			`<p>` + text + `</p><p>Second paragraph.</p></div></body></html>`
	}
	mux.HandleFunc("/ch1", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, content("Text one")) })
	mux.HandleFunc("/ch2", func(w http.ResponseWriter, r *http.Request) {
		// A chapter split over two pages.
		fmt.Fprint(w, `<html><body><div id="content"><p>Text two page A.</p></div>
		<a class="next-page" href="/ch2b">More</a></body></html>`)
	})
	mux.HandleFunc("/ch2b", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, content("Text two page B")) })
	mux.HandleFunc("/ch3", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, content("Text three")) })
	mux.HandleFunc("/ch4", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, content("Text four")) })
	mux.HandleFunc("/ch5", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, content("Text five")) })
	mux.HandleFunc("/ch6", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, content("Text six")) })
	mux.HandleFunc("/ch7", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, content("Text seven")) })
	// A book whose first three chapters all fail: the consecutive-failure
	// stop must cap the attempts.
	mux.HandleFunc("/broken", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body><div id="chapters">
			<li><a href="/bad1">Chapter A</a></li>
			<li><a href="/bad2">Chapter B</a></li>
			<li><a href="/bad3">Chapter C</a></li>
			<li><a href="/ch1">Chapter D</a></li>
		</div></body></html>`)
	})
	for _, bad := range []string{"/bad1", "/bad2", "/bad3"} {
		mux.HandleFunc(bad, func(w http.ResponseWriter, r *http.Request) {
			site.badAttempts++
			http.Error(w, "broken", http.StatusInternalServerError)
		})
	}
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example/", http.StatusFound)
	})
	mux.HandleFunc("/blocked", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	})

	data, err := os.ReadFile(filepath.Join("testdata", "example-source.json"))
	if err != nil {
		t.Fatal(err)
	}
	replaced := bytes.ReplaceAll(data, []byte("https://novels.example"), []byte(site.server.URL))
	source, err := decodeSource(replaced, "test")
	if err != nil {
		t.Fatalf("test source: %v", err)
	}
	// The politeness floor (200 ms) keeps the suite quick.
	source.DelayMs = 200
	if mutate != nil {
		mutate(source)
	}
	site.source = source
	return site
}

func engineFor(t *testing.T, site *testSite, caps Caps) *Engine {
	t.Helper()
	return NewEngine(site.source, newFetcher(nil), caps)
}

func TestEngineSearch(t *testing.T) {
	site := newTestSite(t, nil)
	results, err := engineFor(t, site, Caps{}).Search(context.Background(), "\u7231", 1)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) != 2 { // the evil.example hit is dropped
		t.Fatalf("results=%d %+v", len(results), results)
	}
	first := results[0]
	if first.Title != "Love Story" || first.Author != "Ann" || first.Intro != "A tale." {
		t.Errorf("first=%+v", first)
	}
	if first.URL != site.server.URL+"/book/1" {
		t.Errorf("url=%q", first.URL)
	}
	if first.LatestChapter != "Chapter 6" {
		t.Errorf("latest=%q", first.LatestChapter)
	}
}

func TestEngineBookAndToc(t *testing.T) {
	site := newTestSite(t, nil)
	book, err := engineFor(t, site, Caps{}).Book(context.Background(), site.server.URL+"/book/1")
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	if book.Title != "Love Story" || book.Author != "Ann Author" || book.Intro != "A tale of two hearts." {
		t.Errorf("book=%+v", book)
	}
	// Six chapters after the teaser duplicates are dropped; the cycle back
	// from /toc2 to /toc must not add chapter 7 twice or loop forever.
	var titles []string
	for _, ch := range book.Chapters {
		titles = append(titles, ch.Title)
	}
	want := []string{"Chapter 1", "Chapter 2", "Chapter 3", "Chapter 4", "Chapter 5", "Chapter 6", "Chapter 7"}
	if strings.Join(titles, ",") != strings.Join(want, ",") {
		t.Errorf("chapters=%v", titles)
	}
}

func TestEngineReverse(t *testing.T) {
	site := newTestSite(t, func(src *Source) { src.RuleToc.Reverse = true })
	book, err := engineFor(t, site, Caps{}).Book(context.Background(), site.server.URL+"/book/1")
	if err != nil {
		t.Fatal(err)
	}
	if book.Chapters[0].Title != "Chapter 7" || book.Chapters[len(book.Chapters)-1].Title != "Chapter 1" {
		t.Errorf("not reversed: first=%s last=%s", book.Chapters[0].Title, book.Chapters[len(book.Chapters)-1].Title)
	}
}

func TestEngineChapterPaginationAndRemove(t *testing.T) {
	site := newTestSite(t, nil)
	e := engineFor(t, site, Caps{})
	text, err := e.Chapter(context.Background(), site.server.URL+"/ch2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Text two page A.") || !strings.Contains(text, "Text two page B") {
		t.Errorf("text=%q", text)
	}
	if strings.Contains(text, "BUY NOW") {
		t.Errorf("ad not removed: %q", text)
	}
}

func TestEngineDownloadAndResume(t *testing.T) {
	site := newTestSite(t, nil)
	dir := t.TempDir()
	opts := DownloadOptions{Dir: dir, Format: "epub", NameFor: func(title, author string) string { return "Love_Story" }}
	bookURL := site.server.URL + "/book/1"

	// A chapter-capped run writes a usable file and keeps the work dir.
	capped, err := engineFor(t, site, Caps{MaxChapters: 3}).Download(context.Background(), bookURL, opts)
	if err != nil {
		t.Fatalf("capped: %v", err)
	}
	if capped.Complete || capped.ChaptersDone != 3 || capped.ChaptersTotal != 7 {
		t.Fatalf("capped=%+v", capped)
	}
	if _, err := os.Stat(filepath.Join(dir, "Love_Story.novelpart")); err != nil {
		t.Fatalf("work dir gone: %v", err)
	}

	// The resumed run finishes the book and matches an uninterrupted one.
	done, err := engineFor(t, site, Caps{}).Download(context.Background(), bookURL, opts)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !done.Complete || done.ChaptersDone != 7 {
		t.Fatalf("done=%+v", done)
	}
	if _, err := os.Stat(filepath.Join(dir, "Love_Story.novelpart")); !os.IsNotExist(err) {
		t.Errorf("work dir survived completion: %v", err)
	}
	uninterrupted, err := engineFor(t, site, Caps{}).Download(context.Background(), bookURL, DownloadOptions{
		Dir: t.TempDir(), Format: "epub", NameFor: opts.NameFor,
	})
	if err != nil {
		t.Fatalf("fresh: %v", err)
	}
	a := readFile(t, done.Path)
	b := readFile(t, uninterrupted.Path)
	if !bytes.Equal(a, b) {
		t.Errorf("resumed file differs from the uninterrupted download (%d vs %d bytes)", len(a), len(b))
	}
	// The EPUB is readable and carries the book metadata.
	format, err := ebookmeta.Detect(bytes.NewReader(a), int64(len(a)))
	if err != nil || format != ebookmeta.FormatEPUB {
		t.Fatalf("detect=%q %v", format, err)
	}
	meta, _, err := ebookmeta.ReadFile(done.Path)
	if err != nil {
		t.Fatalf("read meta: %v", err)
	}
	if meta.Title != "Love Story" || len(meta.Authors) != 1 || meta.Authors[0] != "Ann Author" {
		t.Errorf("meta=%+v", meta)
	}
}

func TestEngineDownloadTXT(t *testing.T) {
	site := newTestSite(t, nil)
	dir := t.TempDir()
	res, err := engineFor(t, site, Caps{}).Download(context.Background(), site.server.URL+"/book/1", DownloadOptions{
		Dir: dir, Format: "txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Format != "txt" || !strings.HasSuffix(res.Path, ".txt") {
		t.Fatalf("result=%+v", res)
	}
	data := readFile(t, res.Path)
	for _, want := range []string{"Love Story", "Ann Author", "Text one", "----------"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("txt misses %q", want)
		}
	}
	if bytes.Contains(data, []byte("BUY NOW")) {
		t.Error("txt carries the ad")
	}
}

func TestEngineConsecutiveFailuresStop(t *testing.T) {
	site := newTestSite(t, func(src *Source) { src.RuleBookInfo = nil })
	// The book page is its own TOC; the first three chapters fail. After
	// three consecutive failures the run stops instead of hammering the
	// site, and Download reports that no chapter could be fetched.
	_, err := engineFor(t, site, Caps{}).Download(context.Background(), site.server.URL+"/broken", DownloadOptions{
		Dir: t.TempDir(), Format: "txt",
	})
	if err == nil || !strings.Contains(err.Error(), "no chapter") {
		t.Fatalf("err=%v want the no-chapter error", err)
	}
	if site.badAttempts != 3 {
		t.Errorf("broken-chapter attempts=%d want 3 (the stop)", site.badAttempts)
	}
}

func TestEngineRefusesBlockedSite(t *testing.T) {
	site := newTestSite(t, nil)
	_, err := engineFor(t, site, Caps{}).Chapter(context.Background(), site.server.URL+"/blocked")
	if err == nil || !errors.Is(err, errBlocked) {
		t.Fatalf("err=%v want errBlocked", err)
	}
}

func TestEngineRefusesOffHost(t *testing.T) {
	site := newTestSite(t, nil)
	e := engineFor(t, site, Caps{})
	if _, err := e.Chapter(context.Background(), "https://evil.example/ch1"); err == nil || !strings.Contains(err.Error(), "not on the source's hosts") {
		t.Errorf("off-host chapter err=%v", err)
	}
	if _, err := e.Book(context.Background(), "https://evil.example/book"); err == nil {
		t.Error("off-host book accepted")
	}
	// A redirect off the host is refused by the Fetcher.
	_, err := e.page(context.Background(), http.MethodGet, site.server.URL+"/redirect", "")
	if err == nil || !strings.Contains(err.Error(), "refusing to follow") {
		t.Errorf("redirect err=%v", err)
	}
}

func TestEngineURLValidationBeforeRequest(t *testing.T) {
	site := newTestSite(t, nil)
	if _, err := engineFor(t, site, Caps{}).Download(context.Background(), "ftp://x/book", DownloadOptions{Dir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "http(s)") {
		t.Errorf("scheme err=%v", err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}
