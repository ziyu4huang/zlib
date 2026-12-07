package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"charm.land/lipgloss/v2"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/metasource"
	"github.com/heartleo/zlib/internal/novel"
	"github.com/spf13/cobra"
)

func init() {
	novelCmd.AddCommand(novelSearchCmd, novelDownloadCmd, novelSourceCmd)
	novelSourceCmd.AddCommand(novelSourceListCmd, novelSourcePathCmd, novelSourceValidateCmd, novelSourceCheckCmd)
	rootCmd.AddCommand(novelCmd)
}

// novelSourcesDir is where the book-source rule files live: config dir +
// novel. It is derived, not configured, so the path cannot drift between the
// commands that read it and the docs that name it.
func novelSourcesDir() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "novel"), nil
}

var novelCmd = &cobra.Command{
	Use:   "novel",
	Short: "Search and download free web novels from book-source rule files",
	Long: `Search and download free-to-read web novels described by book-source rule files.

A source is a JSON rule file with the site's URLs and the CSS selectors of its
pages. Sources live in the directory ` + "`zlib novel source path`" + ` prints; the
example in the documentation shows the schema. Downloading needs no Z-Library
session, and the rules only reach anonymous, publicly readable pages.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

var novelSearchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search the book sources for a title",
	Args:  cobra.ExactArgs(1),
	RunE:  runNovelSearch,
}

var novelDownloadCmd = &cobra.Command{
	Use:   "download <url>",
	Short: "Download a novel and assemble it as EPUB or TXT",
	Args:  cobra.ExactArgs(1),
	RunE:  runNovelDownload,
}

var novelSourceCmd = &cobra.Command{
	Use:   "source",
	Short: "Manage the book-source rule files",
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

var novelSourceListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the installed book sources",
	RunE:  runNovelSourceList,
}

var novelSourcePathCmd = &cobra.Command{
	Use:   "path",
	Short: "Print the book-source directory",
	RunE:  runNovelSourcePath,
}

var novelSourceValidateCmd = &cobra.Command{
	Use:   "validate <file.json>",
	Short: "Check a rule file's schema without installing it",
	Args:  cobra.ExactArgs(1),
	RunE:  runNovelSourceValidate,
}

var novelSourceCheckCmd = &cobra.Command{
	Use:   "check <id>",
	Short: "Exercise an installed source's rules against the live site",
	Args:  cobra.ExactArgs(1),
	RunE:  runNovelSourceCheck,
}

func init() {
	novelSearchCmd.Flags().String("source", "", "Book source id (the rule file's stem); omit to search every enabled source")
	novelSearchCmd.Flags().IntP("page", "p", 1, "Page number")
	novelSearchCmd.Flags().IntP("count", "n", defaultSearchPageSize, "Results per source to show")
	novelSearchCmd.Flags().Bool("json", false, "Print results as JSON")
	novelDownloadCmd.Flags().String("source", "", "Book source id (required)")
	novelDownloadCmd.Flags().String("format", "epub", "Output format: epub or txt")
	novelDownloadCmd.Flags().Int("max-chapters", 0, "Stop after this many chapters (default 2000)")
	novelDownloadCmd.Flags().Int("max-mb", 0, "Stop after this many megabytes of text (default 64)")
	novelDownloadCmd.Flags().Bool("send-to-kindle", false, "Send the assembled book to Kindle")
	novelDownloadCmd.Flags().Bool("send-to-weread", false, "Import the assembled book into WeRead")
	novelDownloadCmd.Flags().Bool("json", false, "Print the result as JSON")
	addDestDirFlag(novelDownloadCmd)
	novelSourceCheckCmd.Flags().String("query", "", "Search keyword to exercise the search rules with")
}

// novelEngines loads the source the flags name, or every enabled searchable
// source when none is named, each bound to caps.
func novelEngines(name string, caps novel.Caps) ([]*novel.Engine, error) {
	dir, err := novelSourcesDir()
	if err != nil {
		return nil, err
	}
	f := novel.NewFetcher()
	if name != "" {
		src, err := novel.FindSource(dir, name)
		if err != nil {
			return nil, err
		}
		if !src.Enabled {
			return nil, fmt.Errorf("source %q is disabled (set \"enabled\": true in %s.json)", name, name)
		}
		return []*novel.Engine{novel.NewEngine(src, f, caps)}, nil
	}
	sources, err := novel.LoadSources(dir)
	if err != nil {
		return nil, err
	}
	var engines []*novel.Engine
	for _, src := range sources {
		if src.Enabled && src.SearchURL != nil {
			engines = append(engines, novel.NewEngine(src, f, caps))
		}
	}
	if len(engines) == 0 {
		return nil, fmt.Errorf("no book sources with search rules are installed (see `zlib novel source path`)")
	}
	return engines, nil
}

func runNovelSearch(cmd *cobra.Command, args []string) error {
	query := args[0]
	name, _ := cmd.Flags().GetString("source")
	page, _ := cmd.Flags().GetInt("page")
	count, _ := cmd.Flags().GetInt("count")
	jsonOut, _ := cmd.Flags().GetBool("json")
	engines, err := novelEngines(name, novel.Caps{})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
	defer stop()

	result := novelSearchResult{Query: query, Page: page, Results: []novelSearchHit{}, Errors: []novelSourceError{}}
	for _, engine := range engines {
		hits, err := engine.Search(ctx, query, page)
		if err != nil {
			if ctx.Err() != nil {
				return errCancelled
			}
			result.Errors = append(result.Errors, novelSourceError{Source: engine.Source().ID, Error: err.Error()})
			continue
		}
		if count > 0 && len(hits) > count {
			hits = hits[:count]
		}
		for _, h := range hits {
			result.Results = append(result.Results, novelSearchHit{Source: engine.Source().ID, SearchResult: h})
		}
	}
	if jsonOut {
		return printJSONTo(cmd.OutOrStdout(), result)
	}
	if len(result.Results) == 0 {
		for _, e := range result.Errors {
			lipgloss.Fprintf(os.Stderr, "%s %s: %s\n", colorRed(symbolError), e.Source, e.Error)
		}
		return fmt.Errorf("no matches for %q", query)
	}
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintf(w, "TITLE\tAUTHOR\tSOURCE\tLATEST\n")
	for _, h := range result.Results {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", truncateCell(h.Title, 42), truncateCell(h.Author, 16), h.Source, truncateCell(h.LatestChapter, 24))
	}
	w.Flush()
	for _, e := range result.Errors {
		lipgloss.Fprintf(os.Stderr, "%s %s: %s\n", colorRed(symbolError), e.Source, e.Error)
	}
	return nil
}

func truncateCell(s string, n int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n-1]) + "…"
}

func runNovelDownload(cmd *cobra.Command, args []string) error {
	bookURL := args[0]
	name, _ := cmd.Flags().GetString("source")
	format, _ := cmd.Flags().GetString("format")
	maxChapters, _ := cmd.Flags().GetInt("max-chapters")
	maxMB, _ := cmd.Flags().GetInt("max-mb")
	jsonOut, _ := cmd.Flags().GetBool("json")
	if name == "" {
		return &usageError{errors.New("--source is required: name the book source the URL belongs to (see `zlib novel source list`)")}
	}
	if format != "epub" && format != "txt" {
		return &usageError{fmt.Errorf("--format %q must be epub or txt", format)}
	}
	dir, err := destDirFlag(cmd)
	if err != nil {
		return err
	}
	engine, err := novelEngines(name, novel.Caps{MaxChapters: maxChapters, MaxBytes: int64(maxMB) << 20})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	opts := novel.DownloadOptions{
		Dir:    dir,
		Format: format,
		NameFor: func(title, author string) string {
			return metasource.FileNameWith(metaNameLayout(), title, splitAuthorNames(author), "")
		},
		Progress: func(done, total int) {
			if jsonOut || done == 0 || done%10 != 0 && done != total {
				return
			}
			lipgloss.Fprintf(os.Stderr, "  %s %d/%d chapters\n", colorCyan(symbolInfo), done, total)
		},
	}
	result, err := engine[0].Download(ctx, bookURL, opts)
	if err != nil {
		if ctx.Err() != nil {
			return errCancelled
		}
		// The exit classifier turns network failures and blocks into
		// exitNetwork; everything else exits 1.
		return err
	}
	path := result.Path
	if abs, absErr := filepath.Abs(path); absErr == nil {
		path = abs
	}
	doc := novelDownloadResult{
		Source: name, Title: result.Title, Author: result.Author,
		Path: path, Format: result.Format,
		ChaptersTotal: result.ChaptersTotal, ChaptersDone: result.ChaptersDone,
		Complete: result.Complete, Bytes: result.Bytes, Skipped: result.Skipped,
	}

	// Each target runs even when the other failed; the first failure
	// decides the exit status.
	var deliveryErr error
	kindle, _ := cmd.Flags().GetBool("send-to-kindle")
	weread, _ := cmd.Flags().GetBool("send-to-weread")
	if kindle {
		to, err := sendDownloadedFileToKindle(path, !jsonOut)
		doc.Kindle = &kindleResult{Sent: err == nil, To: to}
		if err != nil {
			doc.Kindle.Error = err.Error()
			deliveryErr = &deliveryError{target: targetKindle, path: path, err: err}
		}
	}
	if weread {
		imported, err := sendDownloadedFileToWeRead(path, !jsonOut)
		doc.WeRead = newWeReadResult(imported, err)
		if err != nil {
			if hint := wereadErrorHint(err, wereadLoginCLI); hint != "" {
				doc.WeRead.Error += ". " + hint
			}
			if deliveryErr == nil {
				deliveryErr = &deliveryError{target: targetWeRead, path: path, err: err}
			} else if !jsonOut {
				lipgloss.Fprintln(os.Stderr, formatCLIError(&deliveryError{target: targetWeRead, path: path, err: err}))
			}
		}
	}
	if jsonOut {
		if err := printJSONTo(cmd.OutOrStdout(), doc); err != nil {
			return err
		}
	} else {
		lipgloss.Fprintf(os.Stdout, "%s Saved to: %s (%d of %d chapters)\n",
			colorGreen(symbolSuccess), colorGreen(path), doc.ChaptersDone, doc.ChaptersTotal)
		if !doc.Complete {
			lipgloss.Fprintf(os.Stdout, "%s Incomplete: run the same command again to fetch the rest.\n",
				colorCyan(symbolInfo))
		}
	}
	if ctx.Err() != nil {
		// A Ctrl-C mid-download still leaves the usable partial file, so the
		// message above already names it; the exit code stays a cancellation.
		return errCancelled
	}
	return deliveryErr
}

func splitAuthorNames(author string) []string {
	var out []string
	for _, a := range strings.Split(author, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

func runNovelSourceList(cmd *cobra.Command, args []string) error {
	dir, err := novelSourcesDir()
	if err != nil {
		return err
	}
	sources, err := novel.LoadSources(dir)
	if err != nil {
		return err
	}
	if len(sources) == 0 {
		lipgloss.Fprintf(os.Stdout, "No book sources installed. Rule files go in %s\n", dir)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintf(w, "ID\tNAME\tENABLED\tHOST\n")
	for _, s := range sources {
		state := "no"
		if s.Enabled {
			state = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.ID, truncateCell(s.BookSourceName, 28), state, s.Host())
	}
	w.Flush()
	return nil
}

func runNovelSourcePath(cmd *cobra.Command, args []string) error {
	dir, err := novelSourcesDir()
	if err != nil {
		return err
	}
	fmt.Println(dir)
	return nil
}

func runNovelSourceValidate(cmd *cobra.Command, args []string) error {
	path := args[0]
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	id := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if _, err := novel.DecodeSource(data, id); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	lipgloss.Fprintf(os.Stdout, "%s %s is a valid book source (install it by moving it to %s as %s.json)\n",
		colorGreen(symbolSuccess), filepath.Base(path), mustSourcesDirForMessage(), id)
	return nil
}

func mustSourcesDirForMessage() string {
	dir, err := novelSourcesDir()
	if err != nil {
		return "<config dir>/novel"
	}
	return dir
}

func runNovelSourceCheck(cmd *cobra.Command, args []string) error {
	name := args[0]
	query, _ := cmd.Flags().GetString("query")
	engines, err := novelEngines(name, novel.Caps{})
	if err != nil {
		return err
	}
	engine := engines[0]
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
	defer stop()

	steps := func(stage, detail string) {
		lipgloss.Fprintf(os.Stdout, "%s %s %s\n", colorGreen(symbolSuccess), stage, detail)
	}
	var book *novel.Book
	if query != "" && engine.Source().SearchURL != nil {
		hits, err := engine.Search(ctx, query, 1)
		if err != nil {
			return fmt.Errorf("search failed: %w", err)
		}
		if len(hits) == 0 {
			return fmt.Errorf("search returned no matches for %q", query)
		}
		steps("search:", fmt.Sprintf("%d matches; first=%q", len(hits), hits[0].Title))
		if book, err = engine.Book(ctx, hits[0].URL); err != nil {
			return fmt.Errorf("book page or TOC failed: %w", err)
		}
	} else {
		lipgloss.Fprintf(os.Stdout, "%s no --query given; pass a book URL next time to skip the search stage\n", colorCyan(symbolInfo))
		lipgloss.Fprintf(os.Stderr, "%s a book URL is needed to check the TOC rules\n", colorCyan(symbolInfo))
		return &usageError{errors.New("give --query to exercise the search rules, or use `zlib novel download <url>` directly")}
	}
	steps("book:", fmt.Sprintf("%q by %s", book.Title, book.Author))
	steps("toc:", fmt.Sprintf("%d chapters; first=%q last=%q", len(book.Chapters), firstOr(book.Chapters, "Chapter"), lastOr(book.Chapters, "Chapter")))
	text, err := engine.Chapter(ctx, book.Chapters[0].URL)
	if err != nil {
		return fmt.Errorf("first chapter failed: %w", err)
	}
	runes := len([]rune(text))
	steps("chapter:", fmt.Sprintf("first chapter %q holds %d characters", book.Chapters[0].Title, runes))
	if runes < 100 {
		lipgloss.Fprintf(os.Stderr, "%s the chapter text is short; ruleContent.content may match the wrong element\n", colorCyan(symbolInfo))
	}
	return nil
}

func firstOr(chapters []novel.Chapter, fallback string) string {
	if len(chapters) == 0 {
		return fallback
	}
	return chapters[0].Title
}

func lastOr(chapters []novel.Chapter, fallback string) string {
	if len(chapters) == 0 {
		return fallback
	}
	return chapters[len(chapters)-1].Title
}
