package novel

import (
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// document is a decoded, parsed page with its base URL for resolving the
// relative links rules produce.
type document struct {
	root *html.Node
	raw  string
	url  *url.URL
}

func newDocument(raw, pageURL string) (*document, error) {
	root, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("page parse failed: %w", err)
	}
	d := &document{root: root, raw: raw}
	if pageURL != "" {
		u, err := url.Parse(pageURL)
		if err != nil {
			return nil, fmt.Errorf("bad page URL %q: %w", pageURL, err)
		}
		d.url = u
	}
	return d, nil
}

// resolve turns a rule-extracted link into an absolute http(s) URL.
func (d *document) resolve(href string) (string, error) {
	href = strings.TrimSpace(href)
	if href == "" {
		return "", fmt.Errorf("empty link")
	}
	if d.url == nil {
		u, err := url.Parse(href)
		if err != nil {
			return "", fmt.Errorf("bad link %q: %w", href, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return "", fmt.Errorf("link %q is not http(s)", href)
		}
		return u.String(), nil
	}
	u, err := d.url.Parse(href)
	if err != nil {
		return "", fmt.Errorf("bad link %q: %w", href, err)
	}
	u.Fragment = ""
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("link %q is not http(s)", href)
	}
	return u.String(), nil
}

// attr returns the value of the attribute name on n, or "".
func (d *document) attr(n *html.Node, name string) string {
	if n == nil || n.Type != html.ElementNode {
		return ""
	}
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, name) {
			return a.Val
		}
	}
	return ""
}

// skipped elements never contribute text.
var skipElements = map[string]bool{
	"script":   true,
	"style":    true,
	"noscript": true,
	"template": true,
	"head":     true,
}

// blockElements end a line: their boundaries are paragraph boundaries in
// source markup.
var blockElements = map[string]bool{
	"address": true, "article": true, "blockquote": true, "dd": true,
	"details": true, "div": true, "dl": true, "dt": true, "fieldset": true,
	"figcaption": true, "figure": true, "footer": true, "form": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "li": true, "main": true, "nav": true, "ol": true,
	"p": true, "pre": true, "section": true, "summary": true, "table": true,
	"td": true, "th": true, "tr": true, "ul": true,
}

// text renders n's contents as block-aware text: block boundaries and <br>
// become newlines, skipped elements contribute nothing, lines are trimmed and
// blank lines collapse. Text nodes are never re-wrapped.
func (d *document) text(n *html.Node) string {
	var lines []string
	var buf strings.Builder
	flush := func() {
		if line := strings.TrimSpace(buf.String()); line != "" {
			lines = append(lines, line)
		}
		buf.Reset()
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			// Newlines in the source markup are layout noise once block
			// elements decide the breaks; every other space is content.
			text := strings.Map(func(r rune) rune {
				if r == '\n' || r == '\r' {
					return ' '
				}
				return r
			}, n.Data)
			buf.WriteString(text)
		case html.ElementNode:
			name := strings.ToLower(n.Data)
			if skipElements[name] {
				return
			}
			if blockElements[name] {
				flush()
			}
			if name == "br" {
				flush()
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			if blockElements[name] {
				flush()
			}
		default:
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
	}
	if n.Type == html.ElementNode && blockElements[strings.ToLower(n.Data)] {
		// A whole block was selected: its inner boundaries matter, the outer
		// ones do not add empty edges.
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		flush()
	} else {
		walk(n)
		flush()
	}
	return strings.Join(lines, "\n")
}

// metaCharset returns the charset named by a <meta> tag in the first kilobyte
// of raw page source, or "". Only the prefix is scanned so a huge page
// without a meta declaration costs nothing.
func metaCharset(raw string) string {
	head := raw
	if len(head) > 1024 {
		head = head[:1024]
	}
	lower := strings.ToLower(head)
	for _, marker := range []string{"charset=", "encoding="} {
		i := strings.Index(lower, marker)
		if i < 0 {
			continue
		}
		rest := head[i+len(marker):]
		rest = strings.TrimLeft(strings.ToLower(rest), " \t")
		if strings.HasPrefix(rest, "\"") || strings.HasPrefix(rest, "'") {
			q := rest[0]
			rest = rest[1:]
			if j := strings.IndexByte(rest, q); j >= 0 {
				rest = rest[:j]
			}
		} else {
			cut := strings.IndexFunc(rest, func(r rune) bool {
				return !isCharsetRune(r)
			})
			if cut >= 0 {
				rest = rest[:cut]
			}
		}
		rest = strings.Trim(rest, "\"' \t/;-")
		if rest != "" {
			return rest
		}
	}
	return ""
}

func isCharsetRune(r rune) bool {
	return r > ' ' && r != '"' && r != '\'' && r != '/' && r != '>' && r != ';' && r != '='
}
