package cli

import (
	"github.com/heartleo/zlib/internal/novel"
)

// novelSearchHit is one search result with the source that produced it.
type novelSearchHit struct {
	Source string `json:"source"`
	novel.SearchResult
}

// novelSourceError reports one source's search failure without stopping the
// others.
type novelSourceError struct {
	Source string `json:"source"`
	Error  string `json:"error"`
}

// novelSearchResult is the `novel search --json` document.
type novelSearchResult struct {
	Query   string             `json:"query"`
	Page    int                `json:"page"`
	Results []novelSearchHit   `json:"results"`
	Errors  []novelSourceError `json:"errors,omitempty"`
}

// novelDownloadResult is the `novel download --json` document.
type novelDownloadResult struct {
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
