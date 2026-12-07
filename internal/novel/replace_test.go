package novel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// TestEngineContentReplace strips site watermarks declared in the source's
// replace rules, after all pages of a chapter are joined.
func TestEngineContentReplace(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	mux.HandleFunc("/toc", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><div id="chapters"><li><a href="/ch1">Chapter 1</a></li></div></body></html>`))
	})
	mux.HandleFunc("/ch1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><div id="content">
		請記住本站域名: <b>Watermark Site</b>
		Chapter 1 title<br>
		Real first paragraph。主<br>
		Second paragraph。古
		</div></body></html>`))
	})

	src := exampleSource(t)
	src.BookSourceURL = server.URL
	src.Charset = "utf-8"  // the test server writes UTF-8
	src.RuleBookInfo = nil // the TOC page is the book page
	src.RuleToc.NextTocURL = rule{}
	if err := src.validate(); err != nil {
		t.Fatal(err)
	}
	src.RuleContent.Replace = []contentReplace{
		// The notice line also carries the chapter title on this markup.
		{Pattern: "(?s)^請記住本站域名:[^\n]*\n", Replacement: ""},
		{Pattern: "(?m)([。！？”…])\\s*[主古齋]\\s*$", Replacement: "$1"},
	}
	for i := range src.RuleContent.Replace {
		re, err := regexp.Compile(src.RuleContent.Replace[i].Pattern)
		if err != nil {
			t.Fatal(err)
		}
		src.RuleContent.Replace[i].re = re
	}
	text, err := NewEngine(src, newFetcher(nil), Caps{}).Chapter(context.Background(), server.URL+"/ch1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "請記住本站域名") || strings.Contains(text, "Watermark Site") {
		t.Errorf("domain notice survived: %q", text)
	}
	if strings.Contains(text, "。主") || strings.Contains(text, "。古") {
		t.Errorf("watermark survived: %q", text)
	}
	if !strings.Contains(text, "Real first paragraph。") || !strings.Contains(text, "Second paragraph。") {
		t.Errorf("real text lost: %q", text)
	}
}

func TestReplacePatternValidation(t *testing.T) {
	src := exampleSource(t)
	src.RuleContent.Replace = []contentReplace{{Pattern: "(?m)unclosed["}}
	if err := src.validate(); err == nil || !strings.Contains(err.Error(), "replace[0].pattern") {
		t.Errorf("err=%v want the pattern index named", err)
	}
}
