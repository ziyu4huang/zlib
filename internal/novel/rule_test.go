package novel

import (
	"strings"
	"testing"
)

func mustRule(t *testing.T, s string) *rule {
	t.Helper()
	r, err := ParseRule(s)
	if err != nil {
		t.Fatalf("ParseRule(%q): %v", s, err)
	}
	return r
}

const testPage = `<!DOCTYPE html>
<html><head><title>Page &amp; Title</title><style>body{color:red}</style></head>
<body>
  <div class="list">
    <div class="item"><h3><a href="/book/1">First Book</a></h3><span class="author">Ann</span></div>
    <div class="item"><h3><a href="/book/2">Second Book</a></h3><span class="author">Beth</span></div>
    <div class="ad">AD TEXT</div>
  </div>
</body></html>`

func testDoc(t *testing.T) *document {
	t.Helper()
	doc, err := newDocument(testPage, "https://novels.example/search")
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestParseRuleKinds(t *testing.T) {
	cases := []struct {
		rule  string
		steps int
		last  stepKind
	}{
		{"css:h3 a", 1, stepCSS},
		{"css:h3 a@href", 1, stepCSS},
		{"@href", 1, stepAttr},
		{"text", 1, stepText},
		{"re:href=\"(/book/\\d+)\"", 1, stepRegex},
	}
	for _, c := range cases {
		r := mustRule(t, c.rule)
		if len(r.steps) != c.steps {
			t.Errorf("%q: %d steps", c.rule, len(r.steps))
		}
		if got := r.steps[len(r.steps)-1].kind; got != c.last {
			t.Errorf("%q: last step kind %v", c.rule, got)
		}
	}
}

func TestParseRuleRejections(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"unknown-thing",
		"css:",
		"css:@href",
		"css:h3 a@",
		"css:h3[[[",
		"re:[unclosed",
		"re:x@nosuchgroup",
		"@",
		"text|ignored", // pipeline separator does not exist; this is one bad step
	}
	for _, s := range cases {
		if _, err := ParseRule(s); err == nil {
			t.Errorf("ParseRule(%q) accepted", s)
		}
	}
}

func TestParseRulePipelineValidation(t *testing.T) {
	good := [][]string{
		{"css:.item", "text"},
		{"css:.item", "@href"},
		{"css:.item", "re:\\d+"},
		{"css:.item@href", "re:\\d+"},
		{"re:key=([^&]+)", "re:-\\d"},
	}
	for _, parts := range good {
		if _, err := parseSteps(parts); err != nil {
			t.Errorf("parseSteps(%v): %v", parts, err)
		}
	}
	bad := [][]string{
		{"text", "css:.item"},
		{"css:.item", "text", "css:.item2"},
		{"@href", "text"},
		{"css:.item", "@href", "text"},
	}
	for _, parts := range bad {
		if _, err := parseSteps(parts); err == nil {
			t.Errorf("parseSteps(%v) accepted", parts)
		}
	}
}

func TestRuleEvalField(t *testing.T) {
	doc := testDoc(t)
	nodes := mustRule(t, "css:.item").selectList(doc, nil)
	if len(nodes) != 2 {
		t.Fatalf("items=%d", len(nodes))
	}
	name := mustRule(t, "css:h3 a")
	if got := name.evalField(doc, nodes[0]); got != "First Book" {
		t.Errorf("name=%q", got)
	}
	author := mustRule(t, "css:.author")
	if got := author.evalField(doc, nodes[1]); got != "Beth" {
		t.Errorf("author=%q", got)
	}
	link := mustRule(t, "css:h3 a@href")
	if got := link.evalField(doc, nodes[0]); got != "/book/1" {
		t.Errorf("href=%q", got)
	}
	// A bare attribute reads the context node itself.
	bareAttr := mustRule(t, "@href")
	linkNodes := mustRule(t, "css:h3 a").selectList(doc, nil)
	if got := bareAttr.evalField(doc, linkNodes[0]); got != "/book/1" {
		t.Errorf("bare href=%q", got)
	}
	// A bare text rule reads the context node's block-aware text.
	bareText := mustRule(t, "text")
	if got := bareText.evalField(doc, nodes[0]); !strings.Contains(got, "First Book") || !strings.Contains(got, "Ann") {
		t.Errorf("bare text=%q", got)
	}
}

func TestRuleEvalListAndRegex(t *testing.T) {
	doc := testDoc(t)
	links := mustRule(t, "css:.item h3 a@href").evalList(doc, nil)
	if len(links) != 2 || links[0] != "/book/1" || links[1] != "/book/2" {
		t.Errorf("links=%v", links)
	}
	// re: as the first step matches the page source.
	re := mustRule(t, `re:href="(/book/\d+)"`)
	if got := re.evalField(doc, nil); got != "/book/1" {
		t.Errorf("first re=%q", got)
	}
	// re: with a named group.
	named := mustRule(t, `re:href="(?P<id>/book/\d+)"@id`)
	if got := named.evalField(doc, nil); got != "/book/1" {
		t.Errorf("named group=%q", got)
	}
	// A pipeline: the selector's attribute values feed the regex.
	parts, err := parseSteps([]string{"css:.item h3 a@href", `re:/book/(\d+)`})
	if err != nil {
		t.Fatal(err)
	}
	got := parts.evalList(doc, nil)
	if len(got) != 2 || got[0] != "1" || got[1] != "2" {
		t.Errorf("pipeline=%v", got)
	}
	// Entities decode in extracted text.
	title := mustRule(t, "css:title")
	if got := title.evalField(doc, nil); got != "Page & Title" {
		t.Errorf("title=%q", got)
	}
	// Style content never leaks into text.
	if strings.Contains(mustRule(t, "css:body").evalField(doc, nil), "color:red") {
		t.Error("style text leaked")
	}
}

func TestRuleIsSelector(t *testing.T) {
	if !mustRule(t, "css:#chapters li a").isSelector() {
		t.Error("plain selector is not a selector")
	}
	if mustRule(t, "css:#chapters li a@href").isSelector() {
		t.Error("attribute rule is a selector")
	}
	if mustRule(t, "text").isSelector() {
		t.Error("text rule is a selector")
	}
}
