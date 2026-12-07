package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/heartleo/zlib/internal/metasource"
	"github.com/heartleo/zlib/internal/novel"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpNovelHit is one search result an agent can pass to download_novel.
type mcpNovelHit struct {
	Source        string `json:"source" jsonschema:"Book source id; pass it to download_novel."`
	Title         string `json:"title"`
	URL           string `json:"url" jsonschema:"Book page URL; pass it to download_novel."`
	Author        string `json:"author,omitempty"`
	Intro         string `json:"intro,omitempty"`
	CoverURL      string `json:"cover_url,omitempty"`
	LatestChapter string `json:"latest_chapter,omitempty"`
}

type mcpNovelSourceError struct {
	Source string `json:"source"`
	Error  string `json:"error"`
}

type mcpSearchNovelsInput struct {
	Query  string `json:"query" jsonschema:"Search keyword."`
	Source string `json:"source,omitempty" jsonschema:"Book source id (see the sources directory); omit to search every enabled source."`
	Page   int    `json:"page,omitempty" jsonschema:"Page number, from 1."`
	Count  int    `json:"count,omitempty" jsonschema:"Results per source, 1 to 50."`
}

type mcpSearchNovelsOutput struct {
	Query   string                `json:"query"`
	Page    int                   `json:"page"`
	Results []mcpNovelHit         `json:"results"`
	Errors  []mcpNovelSourceError `json:"errors,omitempty"`
}

type mcpDownloadNovelInput struct {
	Source       string `json:"source" jsonschema:"Book source id the URL belongs to."`
	URL          string `json:"url" jsonschema:"Book page URL from search_novels."`
	Dir          string `json:"dir,omitempty" jsonschema:"Directory to save into; omit for the default."`
	Format       string `json:"format,omitempty" jsonschema:"Output format: epub (default) or txt."`
	MaxChapters  int    `json:"max_chapters,omitempty" jsonschema:"Fetch at most this many chapters this call; run the tool again on the same URL to resume."`
	SendToKindle bool   `json:"send_to_kindle,omitempty" jsonschema:"Send the assembled book to Kindle after the download."`
	SendToWeRead bool   `json:"send_to_weread,omitempty" jsonschema:"Import the assembled book into WeRead after the download."`
}

type mcpDownloadNovelOutput struct {
	Source        string        `json:"source"`
	Title         string        `json:"title"`
	Author        string        `json:"author,omitempty"`
	Path          string        `json:"path"`
	Format        string        `json:"format"`
	ChaptersTotal int           `json:"chapters_total"`
	ChaptersDone  int           `json:"chapters_done"`
	Complete      bool          `json:"complete"`
	Bytes         int64         `json:"bytes"`
	Skipped       []string      `json:"skipped,omitempty"`
	Kindle        *kindleResult `json:"kindle,omitempty"`
	WeRead        *wereadResult `json:"weread,omitempty"`
}

func handleMCPSearchNovels(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchNovelsInput) (*mcp.CallToolResult, mcpSearchNovelsOutput, error) {
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return nil, mcpSearchNovelsOutput{}, errors.New("query must not be empty")
	}
	page := in.Page
	if page <= 0 {
		page = 1
	}
	count := in.Count
	if count <= 0 {
		count = defaultMCPSearchCount
	}
	if count > 50 {
		count = 50
	}
	engines, err := novelEngines(strings.TrimSpace(in.Source), novel.Caps{})
	if err != nil {
		return nil, mcpSearchNovelsOutput{}, formatMCPError(err)
	}
	out := mcpSearchNovelsOutput{Query: query, Page: page, Results: []mcpNovelHit{}}
	for _, engine := range engines {
		hits, err := engine.Search(ctx, query, page)
		if err != nil {
			if ctx.Err() != nil {
				// A cancelled call is not a source failure; report it as the
				// call's own error so the client can stop.
				return nil, mcpSearchNovelsOutput{}, ctx.Err()
			}
			out.Errors = append(out.Errors, mcpNovelSourceError{Source: engine.Source().ID, Error: err.Error()})
			continue
		}
		if len(hits) > count {
			hits = hits[:count]
		}
		for _, h := range hits {
			out.Results = append(out.Results, mcpNovelHit{
				Source:        engine.Source().ID,
				Title:         h.Title,
				URL:           h.URL,
				Author:        h.Author,
				Intro:         h.Intro,
				CoverURL:      h.CoverURL,
				LatestChapter: h.LatestChapter,
			})
		}
	}
	return nil, out, nil
}

func handleMCPDownloadNovel(ctx context.Context, req *mcp.CallToolRequest, in mcpDownloadNovelInput) (*mcp.CallToolResult, mcpDownloadNovelOutput, error) {
	policy := mcpOptions(ctx)
	if policy.ReadOnly || policy.DisableDownload {
		return nil, mcpDownloadNovelOutput{}, errors.New("downloads are disabled for this MCP server")
	}
	if in.SendToKindle && policy.DisableKindle {
		return nil, mcpDownloadNovelOutput{}, errors.New("Kindle delivery is disabled for this MCP server")
	}
	if in.SendToWeRead && policy.DisableWeRead {
		return nil, mcpDownloadNovelOutput{}, errors.New("WeRead import is disabled for this MCP server")
	}
	sourceID := strings.TrimSpace(in.Source)
	if sourceID == "" {
		return nil, mcpDownloadNovelOutput{}, errors.New("source must not be empty (a book source id from search_novels)")
	}
	bookURL := strings.TrimSpace(in.URL)
	if bookURL == "" {
		return nil, mcpDownloadNovelOutput{}, errors.New("url must not be empty (a book page URL from search_novels)")
	}
	format := strings.TrimSpace(in.Format)
	if format == "" {
		format = "epub"
	}
	dir, err := resolveMCPDownloadDir(in.Dir, policy.AllowedDir)
	if err != nil {
		return nil, mcpDownloadNovelOutput{}, formatMCPError(err)
	}
	engines, err := novelEngines(sourceID, novel.Caps{MaxChapters: in.MaxChapters})
	if err != nil {
		return nil, mcpDownloadNovelOutput{}, formatMCPError(err)
	}
	opts := novel.DownloadOptions{
		Dir:    dir,
		Format: format,
		NameFor: func(title, author string) string {
			if stem := metasource.FileNameWith(metaNameLayout(), title, splitAuthorNames(author), ""); stem != "" {
				return stem
			}
			return title
		},
		Progress: novelChapterProgress(mcpDownloadProgressReporter(ctx, req, ""), in.MaxChapters),
	}
	result, err := engines[0].Download(ctx, bookURL, opts)
	if err != nil {
		return nil, mcpDownloadNovelOutput{}, formatMCPError(err)
	}
	path := result.Path
	if abs, absErr := filepath.Abs(path); absErr == nil {
		path = abs
	}
	out := mcpDownloadNovelOutput{
		Source:        sourceID,
		Title:         result.Title,
		Author:        result.Author,
		Path:          path,
		Format:        result.Format,
		ChaptersTotal: result.ChaptersTotal,
		ChaptersDone:  result.ChaptersDone,
		Complete:      result.Complete,
		Bytes:         result.Bytes,
		Skipped:       result.Skipped,
	}
	// Each target runs even when the other failed; the first failure
	// decides the exit status.
	var deliveryErr error
	if in.SendToKindle {
		to, err := sendDownloadedFileToKindle(path, false)
		out.Kindle = &kindleResult{Sent: err == nil, To: to}
		if err != nil {
			out.Kindle.Error = err.Error()
			deliveryErr = &deliveryError{target: targetKindle, path: path, err: err}
		}
	}
	if in.SendToWeRead {
		imported, err := sendDownloadedFileToWeRead(path, false)
		out.WeRead = newWeReadResult(imported, err)
		if err != nil {
			if hint := wereadErrorHint(err, wereadLoginCLI); hint != "" {
				out.WeRead.Error += ". " + hint
			}
			if deliveryErr == nil {
				deliveryErr = &deliveryError{target: targetWeRead, path: path, err: err}
			}
		}
	}
	if deliveryErr != nil {
		return nil, out, formatMCPError(deliveryErr)
	}
	return nil, out, nil
}

// novelChapterProgress adapts the file-download progress reporter to chapter
// counts; the reporter's own nil token handling stays.
func novelChapterProgress(fileProgress func(written, total int64), maxChapters int) func(done, total int) {
	if fileProgress == nil {
		return nil
	}
	return func(done, total int) {
		if maxChapters > 0 && maxChapters < total {
			total = maxChapters
		}
		fileProgress(int64(done), int64(total))
	}
}
