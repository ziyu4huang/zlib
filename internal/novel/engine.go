package novel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultCaps are the download limits when the caller sets none.
	DefaultMaxChapters = 2000
	DefaultMaxBytes    = 64 << 20
	// maxTOCPages caps pagination of one table of contents.
	maxTOCPages = 200
	// maxContentPages caps pagination of one chapter (mobile sites split
	// chapters).
	maxContentPages = 20
	// maxConsecutiveFailures stops a broken rule from hammering a site.
	maxConsecutiveFailures = 3
)

// Caps are the download limits.
type Caps struct {
	MaxChapters int
	MaxBytes    int64
}

func (c Caps) withDefaults() Caps {
	if c.MaxChapters <= 0 {
		c.MaxChapters = DefaultMaxChapters
	}
	if c.MaxBytes <= 0 {
		c.MaxBytes = DefaultMaxBytes
	}
	return c
}

// SearchResult is one hit of a source search.
type SearchResult struct {
	Title         string `json:"title"`
	URL           string `json:"url"`
	Author        string `json:"author,omitempty"`
	Intro         string `json:"intro,omitempty"`
	CoverURL      string `json:"cover_url,omitempty"`
	LatestChapter string `json:"latest_chapter,omitempty"`
}

// Chapter is one entry of a table of contents.
type Chapter struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Book is a book page plus its normalised table of contents.
type Book struct {
	Title    string    `json:"title"`
	Author   string    `json:"author,omitempty"`
	Intro    string    `json:"intro,omitempty"`
	CoverURL string    `json:"cover_url,omitempty"`
	URL      string    `json:"url"`
	Chapters []Chapter `json:"chapters"`
}

// Engine runs one source. Create one per operation; the engine is safe for
// sequential use and its Fetcher paces per host.
type Engine struct {
	src  *Source
	f    *Fetcher
	caps Caps
}

// NewEngine returns an engine for src. caps zero values fall back to the
// package defaults.
func NewEngine(src *Source, f *Fetcher, caps Caps) *Engine {
	return &Engine{src: src, f: f, caps: caps.withDefaults()}
}

// Source exposes the engine's source, for progress messages.
func (e *Engine) Source() *Source { return e.src }

// page fetches and parses one page of this source.
func (e *Engine) page(ctx context.Context, method, pageURL, body string) (*document, error) {
	if err := e.checkURL(pageURL); err != nil {
		return nil, err
	}
	data, contentType, finalURL, err := e.f.fetch(ctx, method, pageURL, body, time.Duration(e.src.delay())*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if looksBinary(data) {
		return nil, fmt.Errorf("the response from %s is not a text page", hostOf(pageURL))
	}
	text, err := decodeText(data, contentTypeName(contentType), e.src.Charset)
	if err != nil {
		return nil, err
	}
	return newDocument(text, finalURL)
}

// checkURL refuses anything off the source's hosts before a byte goes out.
func (e *Engine) checkURL(pageURL string) error {
	u, err := url.Parse(pageURL)
	if err != nil {
		return fmt.Errorf("bad URL %q: %w", pageURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("URL %q is not http(s)", pageURL)
	}
	if !e.src.allowsHost(u.Host) {
		return fmt.Errorf("URL %q is not on the source's hosts (bookSourceUrl host %s)", pageURL, e.src.Host())
	}
	return nil
}

// substitute fills {{key}} and {{page}} into a search URL or body.
func substitute(template, key, page string) string {
	return strings.NewReplacer("{{key}}", key, "{{page}}", page).Replace(template)
}

// absolutize resolves a rule-produced URL against the source's base URL.
func (e *Engine) absolutize(ref string) string {
	base, err := url.Parse(e.src.BookSourceURL)
	if err != nil {
		return ref
	}
	rel, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return base.ResolveReference(rel).String()
}

// Search queries one source. page counts from 1.
func (e *Engine) Search(ctx context.Context, key string, page int) ([]SearchResult, error) {
	if e.src.SearchURL == nil {
		return nil, fmt.Errorf("source %s declares no searchUrl", e.src.ID)
	}
	if page < 1 {
		page = 1
	}
	enc, err := e.src.searchEncoding()
	if err != nil {
		return nil, err
	}
	encodedKey := encodeQueryValue(key, enc)
	method := http.MethodGet
	body := ""
	switch e.src.SearchURL.Method {
	case "post":
		method = http.MethodPost
		body = substitute(e.src.SearchURL.Body, encodedKey, fmt.Sprint(page))
	}
	requestURL := substitute(e.src.SearchURL.URL, encodedKey, fmt.Sprint(page))
	doc, err := e.page(ctx, method, e.absolutize(requestURL), body)
	if err != nil {
		return nil, err
	}
	nodes := e.src.RuleSearch.BookList.selectList(doc, nil)
	var out []SearchResult
	for _, node := range nodes {
		item := SearchResult{
			Title:         strings.TrimSpace(e.src.RuleSearch.Name.evalField(doc, node)),
			Author:        strings.TrimSpace(e.src.RuleSearch.Author.evalField(doc, node)),
			Intro:         strings.TrimSpace(e.src.RuleSearch.Intro.evalField(doc, node)),
			LatestChapter: strings.TrimSpace(e.src.RuleSearch.LastChapter.evalField(doc, node)),
		}
		if item.Title == "" {
			continue
		}
		link, err := doc.resolve(e.src.RuleSearch.BookURL.evalField(doc, node))
		if err != nil {
			continue // an unusable link is one dead hit, not a failed search
		}
		if e.checkURL(link) != nil {
			continue // results off the source's hosts are usually ads
		}
		item.URL = link
		if cover := e.src.RuleSearch.CoverURL.evalField(doc, node); cover != "" {
			if resolved, err := doc.resolve(cover); err == nil {
				item.CoverURL = resolved
			}
		}
		out = append(out, item)
		if len(out) >= 100 {
			break
		}
	}
	return out, nil
}

// Book fetches a book page and its full table of contents.
func (e *Engine) Book(ctx context.Context, bookURL string) (*Book, error) {
	if err := e.checkURL(bookURL); err != nil {
		return nil, err
	}
	doc, err := e.page(ctx, http.MethodGet, bookURL, "")
	if err != nil {
		return nil, err
	}
	b := &Book{URL: bookURL}
	if info := e.src.RuleBookInfo; info != nil {
		b.Title = strings.TrimSpace(info.Name.evalField(doc, nil))
		b.Author = strings.TrimSpace(info.Author.evalField(doc, nil))
		b.Intro = strings.TrimSpace(info.Intro.evalField(doc, nil))
		if cover := info.CoverURL.evalField(doc, nil); cover != "" {
			if resolved, err := doc.resolve(cover); err == nil {
				b.CoverURL = resolved
			}
		}
		if toc := info.TocURL.evalField(doc, nil); toc != "" {
			if resolved, err := doc.resolve(toc); err == nil {
				bookURL = resolved
			}
		}
	}
	if b.Title == "" {
		// A source without a book-page title rule: use the last URL path
		// segment so a download still has a name.
		b.Title = titleFromURL(bookURL)
	}
	chapters, err := e.tableOfContents(ctx, bookURL)
	if err != nil {
		return nil, err
	}
	if len(chapters) == 0 {
		return nil, fmt.Errorf("the table of contents of %q is empty (check ruleToc.chapterList)", b.Title)
	}
	b.Chapters = chapters
	return b, nil
}

// tableOfContents walks the TOC pages, following nextTocUrl with a cycle
// guard, then normalises: drop empties, keep the last occurrence of each URL
// (sites list the latest chapters above the full list), optionally reverse.
func (e *Engine) tableOfContents(ctx context.Context, tocURL string) ([]Chapter, error) {
	visited := map[string]bool{}
	var collected []Chapter
	for tocURL != "" && len(visited) < maxTOCPages {
		if visited[tocURL] {
			break
		}
		visited[tocURL] = true
		doc, err := e.page(ctx, http.MethodGet, tocURL, "")
		if err != nil {
			return nil, fmt.Errorf("table of contents page %s: %w", tocURL, err)
		}
		nodes := e.src.RuleToc.ChapterList.selectList(doc, nil)
		for _, node := range nodes {
			ch := Chapter{
				Title: strings.TrimSpace(e.src.RuleToc.ChapterName.evalField(doc, node)),
			}
			link, err := doc.resolve(e.src.RuleToc.ChapterURL.evalField(doc, node))
			if err != nil || ch.Title == "" {
				continue
			}
			ch.URL = link
			collected = append(collected, ch)
		}
		next := ""
		if e.src.RuleToc.NextTocURL.steps != nil {
			next = e.src.RuleToc.NextTocURL.evalField(doc, nil)
			if resolved, err := doc.resolve(next); err == nil {
				next = resolved
			} else {
				next = ""
			}
		}
		tocURL = next
	}
	chapters := keepLastOccurrence(collected)
	if e.src.RuleToc.Reverse {
		for i, j := 0, len(chapters)-1; i < j; i, j = i+1, j-1 {
			chapters[i], chapters[j] = chapters[j], chapters[i]
		}
	}
	return chapters, nil
}

// keepLastOccurrence drops every chapter whose URL appeared before it, so a
// "latest chapters" teaser above the full list cannot scramble the order.
func keepLastOccurrence(in []Chapter) []Chapter {
	seen := map[string]bool{}
	out := make([]Chapter, 0, len(in))
	for i := len(in) - 1; i >= 0; i-- {
		if seen[in[i].URL] {
			continue
		}
		seen[in[i].URL] = true
		out = append(out, in[i])
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func titleFromURL(pageURL string) string {
	u, err := url.Parse(pageURL)
	if err != nil {
		return "untitled"
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	if last := segments[len(segments)-1]; last != "" {
		return strings.TrimSpace(last)
	}
	return u.Host
}

// Chapter fetches one chapter's text, following nextContentUrl pagination,
// and returns its block-aware text.
func (e *Engine) Chapter(ctx context.Context, chapterURL string) (string, error) {
	if err := e.checkURL(chapterURL); err != nil {
		return "", err
	}
	var all strings.Builder
	visited := map[string]bool{}
	for current := chapterURL; current != "" && len(visited) < maxContentPages; {
		if visited[current] {
			break
		}
		visited[current] = true
		doc, err := e.page(ctx, http.MethodGet, current, "")
		if err != nil {
			return "", fmt.Errorf("chapter page %s: %w", current, err)
		}
		removeChildrenOf(doc, e.src.RuleContent.Remove)
		if all.Len() > 0 {
			all.WriteString("\n")
		}
		all.WriteString(e.src.RuleContent.Content.evalField(doc, nil))
		next := ""
		if e.src.RuleContent.NextContentURL.steps != nil {
			next = e.src.RuleContent.NextContentURL.evalField(doc, nil)
			if resolved, err := doc.resolve(next); err == nil {
				next = resolved
			} else {
				next = ""
			}
		}
		current = next
	}
	text := strings.TrimSpace(all.String())
	for _, r := range e.src.RuleContent.Replace {
		text = r.re.ReplaceAllString(text, r.Replacement)
	}
	if text = strings.TrimSpace(text); text == "" {
		return "", errEmptyChapter
	}
	return text, nil
}

var errEmptyChapter = errors.New("the chapter page held no text")

// DownloadOptions tune one download.
type DownloadOptions struct {
	// Format is "epub" (default) or "txt".
	Format string
	// Dir is the destination directory; it must exist.
	Dir string
	// NameFor builds the file stem from the book's metadata. It may return
	// "" to use the book title as-is.
	NameFor func(title, author string) string
	// Progress reports (chapters done, chapters total) after each chapter.
	Progress func(done, total int)
}

// DownloadResult reports one download.
type DownloadResult struct {
	Title         string   `json:"title"`
	Author        string   `json:"author,omitempty"`
	Path          string   `json:"path"`
	Format        string   `json:"format"`
	ChaptersTotal int      `json:"chapters_total"`
	ChaptersDone  int      `json:"chapters_done"`
	Complete      bool     `json:"complete"`
	Bytes         int64    `json:"bytes"`
	Skipped       []string `json:"skipped,omitempty"`
}

// Download fetches the whole book into dir and assembles the file. It is
// resumable: an interrupted download leaves a <stem>.novelpart/ directory
// next to the target and the next call continues it. A download that hit a
// limit (chapters, size) still writes the usable file and reports
// complete=false.
func (e *Engine) Download(ctx context.Context, bookURL string, opts DownloadOptions) (*DownloadResult, error) {
	if opts.Dir == "" {
		return nil, fmt.Errorf("no destination directory")
	}
	book, err := e.Book(ctx, bookURL)
	if err != nil {
		return nil, err
	}
	stem := book.Title
	if opts.NameFor != nil {
		if named := opts.NameFor(book.Title, book.Author); named != "" {
			stem = named
		}
	}
	format := opts.Format
	if format == "" {
		format = "epub"
	}
	if format != "epub" && format != "txt" {
		return nil, fmt.Errorf("format %q must be epub or txt", opts.Format)
	}
	work, resumed, err := openWork(filepath.Join(opts.Dir, stem+".novelpart"), book, e.src.ID, format)
	if err != nil {
		return nil, err
	}
	// This run re-evaluates the caps and completeness from scratch.
	work.state.Capped = false
	if resumed && opts.Progress != nil {
		opts.Progress(len(work.state.Chapters), len(book.Chapters))
	}

	var skipped []string
	failures := 0
	for i := len(work.state.Chapters); i < len(book.Chapters); i++ {
		if err := ctx.Err(); err != nil {
			break
		}
		if len(work.state.Chapters) >= e.caps.MaxChapters {
			work.state.Capped = true
			break
		}
		ch := book.Chapters[i]
		text, err := e.Chapter(ctx, ch.URL)
		if err != nil {
			if errors.Is(err, errBlocked) {
				return nil, err
			}
			skipped = append(skipped, ch.Title)
			failures++
			if failures >= maxConsecutiveFailures {
				break
			}
			continue
		}
		failures = 0
		if err := work.append(ch, text); err != nil {
			return nil, err
		}
		if work.state.Bytes > e.caps.MaxBytes {
			work.state.Capped = true
			break
		}
		if opts.Progress != nil {
			opts.Progress(len(work.state.Chapters), len(book.Chapters))
		}
	}

	result := &DownloadResult{
		Title:         work.state.Title,
		Author:        work.state.Author,
		Format:        format,
		ChaptersTotal: len(book.Chapters),
		ChaptersDone:  len(work.state.Chapters),
		Complete:      !work.state.Capped && len(work.state.Chapters) == len(book.Chapters) && failures == 0,
		Bytes:         work.state.Bytes,
		Skipped:       skipped,
	}
	if len(work.state.Chapters) == 0 {
		return nil, fmt.Errorf("no chapter of %q could be fetched", work.state.Title)
	}
	path, err := work.assemble(opts.Dir, stem)
	if err != nil {
		return nil, err
	}
	result.Path = path
	if result.Complete {
		if err := work.discard(); err != nil {
			return nil, err
		}
	} else {
		work.state.Complete = false
		if err := work.save(); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// tocPrefixMatches reports whether the saved state's chapter list is a strict
// URL prefix of the fresh list, or there is no saved state.
func tocPrefixMatches(state *workState, fresh []Chapter) bool {
	if state == nil || len(state.Chapters) == 0 {
		return true
	}
	if len(state.Chapters) > len(fresh) {
		return false
	}
	for i, saved := range state.Chapters {
		if fresh[i].URL != saved.URL {
			return false
		}
	}
	return true
}

func hostOf(pageURL string) string {
	if u, err := url.Parse(pageURL); err == nil {
		return u.Host
	}
	return pageURL
}

// removeChildrenOf removes every node the selectors match from the document
// tree, so their text cannot reach the chapter body.
func removeChildrenOf(doc *document, selectors []rule) {
	for _, r := range selectors {
		for _, n := range r.selectList(doc, nil) {
			if p := n.Parent; p != nil {
				p.RemoveChild(n)
			}
		}
	}
}
