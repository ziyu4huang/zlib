package novel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/text/encoding"
)

// defaultDelayMs is the wait between two requests to the same host when a
// source does not set delayMs.
const defaultDelayMs = 1000

// Source is one book-source file. Field names follow legado's book-source
// format for the supported subset, so existing legado sources can be ported
// by trimming the fields zlib does not implement; anything else is rejected
// by name. Sources are data files in the zlib config directory, never
// committed to the repository.
type Source struct {
	// ID is the file stem, the name CLI and MCP callers pass as --source.
	ID                string `json:"-"`
	BookSourceURL     string `json:"bookSourceUrl"`
	BookSourceName    string `json:"bookSourceName"`
	BookSourceComment string `json:"bookSourceComment,omitempty"`
	Enabled           bool   `json:"enabled"`
	// Charset declares the site encoding, "auto" (the default) to detect.
	Charset string   `json:"charset,omitempty"`
	DelayMs int      `json:"delayMs,omitempty"`
	Hosts   []string `json:"hosts,omitempty"`
	// SearchURL is optional: a source without one supports URL downloads
	// only, and search skips it.
	SearchURL *searchURLDef `json:"searchUrl,omitempty"`
	// RuleToc and RuleContent are required; RuleSearch is required when
	// SearchURL is set; RuleBookInfo is optional (empty fields fall back to
	// the search result).
	RuleSearch   *searchRules   `json:"ruleSearch,omitempty"`
	RuleBookInfo *bookInfoRules `json:"ruleBookInfo,omitempty"`
	RuleToc      *tocRules      `json:"ruleToc"`
	RuleContent  *contentRules  `json:"ruleContent"`
}

type searchURLDef struct {
	URL    string `json:"url"`
	Method string `json:"method,omitempty"` // get (default) or post
	Body   string `json:"body,omitempty"`
}

type searchRules struct {
	BookList    rule `json:"bookList"`
	Name        rule `json:"name"`
	BookURL     rule `json:"bookUrl"`
	Author      rule `json:"author,omitempty"`
	Intro       rule `json:"intro,omitempty"`
	CoverURL    rule `json:"coverUrl,omitempty"`
	LastChapter rule `json:"lastChapter,omitempty"`
}

type bookInfoRules struct {
	Name     rule `json:"name,omitempty"`
	Author   rule `json:"author,omitempty"`
	Intro    rule `json:"intro,omitempty"`
	CoverURL rule `json:"coverUrl,omitempty"`
	TocURL   rule `json:"tocUrl,omitempty"`
}

type tocRules struct {
	ChapterList rule `json:"chapterList"`
	ChapterName rule `json:"chapterName"`
	ChapterURL  rule `json:"chapterUrl"`
	NextTocURL  rule `json:"nextTocUrl,omitempty"`
	Reverse     bool `json:"reverse,omitempty"`
}

type contentRules struct {
	Content rule   `json:"content"`
	Remove  []rule `json:"remove,omitempty"`
	// Replace rewrites the extracted chapter text with Go regular
	// expressions, for site watermarks and boilerplate a selector cannot
	// reach. Applied after all pages of a chapter are joined.
	Replace        []contentReplace `json:"replace,omitempty"`
	NextContentURL rule             `json:"nextContentUrl,omitempty"`
}

type contentReplace struct {
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement,omitempty"`
	re          *regexp.Regexp
}

var sourceIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// DecodeSource parses and validates a rule file's contents without touching
// the sources directory, for `novel source validate`.
func DecodeSource(data []byte, id string) (*Source, error) {
	return decodeSource(data, id)
}

// knownSourceKeys are the top-level fields a source file may carry. Anything
// else — legado's ruleExplore, header, loginUrl, bookUrlPattern, the *Js
// rule fields and so on — is rejected by name, because silently ignoring a
// rule would produce a source that downloads the wrong text.
var knownSourceKeys = map[string]bool{
	"bookSourceUrl": true, "bookSourceName": true, "bookSourceComment": true,
	"enabled": true, "charset": true, "delayMs": true, "hosts": true,
	"searchUrl": true, "ruleSearch": true, "ruleBookInfo": true,
	"ruleToc": true, "ruleContent": true,
}

// decodeSource parses and validates one source file's contents.
func decodeSource(data []byte, id string) (*Source, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return nil, err
	}
	for k := range keys {
		if !knownSourceKeys[k] {
			return nil, fmt.Errorf("%s is not supported", k)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var s Source
	if err := dec.Decode(&s); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); err == nil {
		return nil, fmt.Errorf("the file holds more than one JSON document")
	}
	s.ID = id
	if err := s.validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

// LoadSources reads every .json book source in dir, sorted by ID. A file that
// fails to parse or validate is a load error naming the file. A missing
// directory simply holds no sources.
func LoadSources(dir string) ([]*Source, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var sources []*Source
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		source, err := decodeSource(data, id)
		if err != nil {
			return nil, fmt.Errorf("source %s: %w", entry.Name(), err)
		}
		sources = append(sources, source)
	}
	return sources, nil
}

// Source looks up one source by ID in dir.
func FindSource(dir, id string) (*Source, error) {
	if !sourceIDPattern.MatchString(id) {
		return nil, fmt.Errorf("invalid source id %q (use the file stem of a source in the sources directory)", id)
	}
	path := filepath.Join(dir, id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no novel source %q (looked for %s.json)", id, id)
		}
		return nil, err
	}
	return decodeSource(data, id)
}

// validate checks the required fields and the shapes the engine relies on.
func (s *Source) validate() error {
	if !sourceIDPattern.MatchString(s.ID) {
		return fmt.Errorf("file stem %q must match %s", s.ID, sourceIDPattern)
	}
	if s.BookSourceURL == "" {
		return fmt.Errorf("bookSourceUrl is required")
	}
	u, err := url.Parse(s.BookSourceURL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("bookSourceUrl %q must be an http(s) URL", s.BookSourceURL)
	}
	if s.BookSourceName == "" {
		return fmt.Errorf("bookSourceName is required")
	}
	if s.DelayMs < 0 || s.DelayMs > 60000 {
		return fmt.Errorf("delayMs %d must be 0 (default) or between 1 and 60000", s.DelayMs)
	}
	for _, host := range s.Hosts {
		if strings.ContainsAny(host, "/@?#") || host == "" {
			return fmt.Errorf("hosts entry %q must be a bare hostname", host)
		}
	}
	if s.SearchURL != nil {
		if err := s.SearchURL.validate(); err != nil {
			return err
		}
		if s.RuleSearch == nil {
			return fmt.Errorf("ruleSearch is required when searchUrl is set")
		}
	}
	if s.SearchURL != nil && s.RuleSearch != nil {
		if !s.RuleSearch.BookList.isSelector() {
			return fmt.Errorf("ruleSearch.bookList must be a single css: selector")
		}
		if len(s.RuleSearch.Name.steps) == 0 || len(s.RuleSearch.BookURL.steps) == 0 {
			return fmt.Errorf("ruleSearch.name and ruleSearch.bookUrl are required")
		}
	}
	if s.RuleToc == nil {
		return fmt.Errorf("ruleToc is required")
	}
	if !s.RuleToc.ChapterList.isSelector() {
		return fmt.Errorf("ruleToc.chapterList must be a single css: selector")
	}
	if len(s.RuleToc.ChapterName.steps) == 0 || len(s.RuleToc.ChapterURL.steps) == 0 {
		return fmt.Errorf("ruleToc.chapterName and ruleToc.chapterUrl are required")
	}
	if s.RuleContent == nil {
		return fmt.Errorf("ruleContent is required")
	}
	if len(s.RuleContent.Content.steps) == 0 {
		return fmt.Errorf("ruleContent.content is required")
	}
	for i, r := range s.RuleContent.Remove {
		if !r.isSelector() {
			return fmt.Errorf("ruleContent.remove[%d] must be a single css: selector", i)
		}
	}
	for i, r := range s.RuleContent.Replace {
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return fmt.Errorf("ruleContent.replace[%d].pattern %q does not compile: %v", i, r.Pattern, err)
		}
		s.RuleContent.Replace[i].re = re
	}
	return nil
}

func (d *searchURLDef) validate() error {
	if d.URL == "" {
		return fmt.Errorf("searchUrl.url is required")
	}
	if err := checkPlaceholders(d.URL); err != nil {
		return fmt.Errorf("searchUrl.url: %w", err)
	}
	if err := checkPlaceholders(d.Body); err != nil {
		return fmt.Errorf("searchUrl.body: %w", err)
	}
	switch m := strings.ToLower(d.Method); m {
	case "", "get":
		d.Method = "get"
	case "post":
		d.Method = "post"
		if d.Body == "" {
			return fmt.Errorf("searchUrl.body is required for a post search")
		}
	default:
		return fmt.Errorf("searchUrl.method %q must be get or post", d.Method)
	}
	return nil
}

// checkPlaceholders rejects any {{...}} placeholder other than {{key}} and
// {{page}}, the only two substitutions the engine performs. In legado these
// are JavaScript bindings, which zlib does not run.
func checkPlaceholders(s string) error {
	for {
		start := strings.Index(s, "{{")
		if start < 0 {
			return nil
		}
		end := strings.Index(s[start:], "}}")
		if end < 0 {
			return fmt.Errorf("unclosed {{ placeholder")
		}
		name := s[start+2 : start+end]
		if name != "key" && name != "page" {
			return fmt.Errorf("placeholder {{%s}} is not supported (only {{key}} and {{page}})", name)
		}
		s = s[start+end+2:]
	}
}

// Host returns the base URL's host.
func (s *Source) Host() string {
	u, _ := url.Parse(s.BookSourceURL)
	return u.Host
}

// allowsHost reports whether urlStr may be fetched: its host is the base
// URL's host or one of the extra hosts.
func (s *Source) allowsHost(host string) bool {
	if host == s.Host() {
		return true
	}
	for _, h := range s.Hosts {
		if strings.EqualFold(host, h) {
			return true
		}
	}
	return false
}

// delay returns the clamped request delay.
func (s *Source) delay() int {
	switch d := s.DelayMs; {
	case d == 0:
		return defaultDelayMs
	case d < 200:
		return 200
	case d > 60000:
		return 60000
	}
	return s.DelayMs
}

// searchEncoding returns the encoder for search keywords, or nil for UTF-8.
func (s *Source) searchEncoding() (encoding.Encoding, error) {
	if s.Charset == "" || strings.EqualFold(s.Charset, "auto") {
		return nil, nil
	}
	return encoderFor(s.Charset)
}
