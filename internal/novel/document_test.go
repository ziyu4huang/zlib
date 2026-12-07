package novel

import (
	"strings"
	"testing"
)

func TestNewDocumentResolvesLinks(t *testing.T) {
	doc, err := newDocument(`<html><body><a href="ch2.html">next</a></body></html>`, "https://novels.example/book/1/toc.html")
	if err != nil {
		t.Fatal(err)
	}
	got, err := doc.resolve("ch2.html")
	if err != nil || got != "https://novels.example/book/1/ch2.html" {
		// A relative link replaces the page's last path segment.
		t.Fatalf("resolve=%q err=%v", got, err)
	}
	absolute, err := doc.resolve("https://other.example/x")
	if err != nil {
		t.Fatalf("absolute resolve: %v", err)
	}
	if absolute == "" {
		t.Error("absolute link lost")
	}
	// Fragments are stripped; javascript: and mailto: are refused.
	if got, err = doc.resolve("toc.html#part2"); err != nil || strings.Contains(got, "#") {
		t.Errorf("fragment kept: %q %v", got, err)
	}
	for _, bad := range []string{"", "javascript:alert(1)", "mailto:a@b.c", "ftp://x/y", "::::"} {
		if _, err := doc.resolve(bad); err == nil {
			t.Errorf("resolve(%q) accepted", bad)
		}
	}
}

func TestDocumentTextWalker(t *testing.T) {
	page := `<html><head><style>.x{}</style><script>var a=1;</script></head>
<body>
  <div id="content">
    <p>First　paragraph</p>
    <p>Second<br>line continues</p>
    <div class="ad">ADVERTISEMENT</div>
    <blockquote>quoted text</blockquote>
    <noscript>no script</noscript>
  </div>
</body></html>`
	doc, err := newDocument(page, "https://novels.example/1")
	if err != nil {
		t.Fatal(err)
	}
	got := doc.text(doc.root)
	for _, want := range []string{"First　paragraph", "Second", "line continues", "quoted text"} {
		if !strings.Contains(got, want) {
			t.Errorf("text misses %q:\n%s", want, got)
		}
	}
	// Script and style contents never appear; an unremoved element such as
	// the ad div does (the content rule's remove list drops it at extraction
	// time, not here).
	if !strings.Contains(got, "ADVERTISEMENT") {
		t.Errorf("page text lost the ad div:\n%s", got)
	}
	for _, banned := range []string{"var a=1", ".x{}", "no script"} {
		if strings.Contains(got, banned) {
			t.Errorf("text leaks %q:\n%s", banned, got)
		}
	}
	// A selected paragraph is the paragraph alone, without empty edges.
	ps := mustRule(t, "css:p").selectList(doc, nil)
	if len(ps) != 2 {
		t.Fatalf("paragraphs=%d", len(ps))
	}
	if got := doc.text(ps[0]); strings.Contains(got, "Second") || got != "First　paragraph" {
		t.Errorf("paragraph text=%q", got)
	}
}

func TestDocumentTextCollapsesBlankLines(t *testing.T) {
	page := `<html><body><div><p>a</p>

	<p>b</p>   </div><div></div><p>c</p></body></html>`
	doc, err := newDocument(page, "")
	if err != nil {
		t.Fatal(err)
	}
	got := doc.text(doc.root)
	if strings.Contains(got, "\n\n") {
		t.Errorf("blank lines survived: %q", got)
	}
	if got != "a\nb\nc" && !strings.HasPrefix(got, "a\nb\nc") {
		t.Errorf("text=%q", got)
	}
}

func TestMetaCharset(t *testing.T) {
	cases := []struct{ raw, want string }{
		{`<html><head><meta charset="gb2312"><title>x</title>`, "gb2312"},
		{`<meta http-equiv="Content-Type" content="text/html; charset=GBK">`, "gbk"},
		{`<meta charset='big5' />`, "big5"},
		{`<meta content="text/html; charset=UTF-8" http-equiv=content-type>`, "utf-8"},
		{`<html><body>no declaration here`, ""},
	}
	for _, c := range cases {
		if got := metaCharset(c.raw); got != c.want {
			t.Errorf("metaCharset(%q)=%q want %q", c.raw, got, c.want)
		}
	}
}
