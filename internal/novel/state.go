package novel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/heartleo/zlib/internal/ebookmeta"
)

// workStateVersion is the resume state's schema version. A state file of any
// other version is discarded, not interpreted.
const workStateVersion = 1

// workState is the on-disk resume state. The chapter text itself lives in
// body.txt as chapter text plus a blank-line separator each; Size counts one
// chapter's slice, so a resume can rebuild every chapter without trusting a
// partially written tail.
type workState struct {
	Version  int             `json:"version"`
	Source   string          `json:"source"`
	BookURL  string          `json:"book_url"`
	Title    string          `json:"title"`
	Author   string          `json:"author,omitempty"`
	Intro    string          `json:"intro,omitempty"`
	Format   string          `json:"format"`
	Chapters []resumeChapter `json:"chapters"`
	Bytes    int64           `json:"bytes"`
	Complete bool            `json:"complete,omitempty"`
	Capped   bool            `json:"capped,omitempty"`
}

type resumeChapter struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Size  int64  `json:"size"`
}

// chapterSeparator ends every chapter's text in body.txt.
var chapterSeparator = []byte("\n\n")

// work is an open download work directory holding state.json and body.txt.
type work struct {
	dir       string
	statePath string
	bodyPath  string
	body      *os.File
	state     *workState
}

// openWork opens (or re-creates) the work directory for book. An existing
// state is adopted when it belongs to the same source and book, has the same
// format, and its chapter list is a strict URL prefix of the fresh table of
// contents; anything else is wiped.
func openWork(dir string, book *Book, sourceID, format string) (*work, bool, error) {
	w := &work{
		dir:       dir,
		statePath: filepath.Join(dir, "state.json"),
		bodyPath:  filepath.Join(dir, "body.txt"),
	}
	saved := w.readState()
	resumable := saved != nil &&
		saved.Version == workStateVersion &&
		saved.Source == sourceID &&
		saved.BookURL == book.URL &&
		saved.Format == format &&
		tocPrefixMatches(saved, book.Chapters) &&
		saved.Bytes >= 0
	if resumable {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, false, err
		}
		if err := os.Truncate(w.bodyPath, saved.Bytes); err != nil {
			return nil, false, err
		}
		w.state = saved
	} else {
		if err := os.RemoveAll(dir); err != nil {
			return nil, false, err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, false, err
		}
		w.state = &workState{
			Version: workStateVersion,
			Source:  sourceID,
			BookURL: book.URL,
			Title:   book.Title,
			Author:  book.Author,
			Intro:   book.Intro,
			Format:  format,
		}
	}
	f, err := os.OpenFile(w.bodyPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return nil, false, err
	}
	w.body = f
	return w, resumable, nil
}

func (w *work) readState() *workState {
	data, err := os.ReadFile(w.statePath)
	if err != nil {
		return nil
	}
	var state workState
	if json.Unmarshal(data, &state) != nil {
		return nil
	}
	return &state
}

// save writes state.json atomically: temp file, fsync, rename.
func (w *work) save() error {
	data, err := json.MarshalIndent(w.state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	temp, err := os.CreateTemp(w.dir, ".state-*.json")
	if err != nil {
		return err
	}
	name := temp.Name()
	_, err = temp.Write(data)
	if err == nil {
		err = temp.Sync()
	}
	if cerr := temp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, w.statePath)
	}
	if err != nil {
		os.Remove(name)
	}
	return err
}

// append records one fetched chapter: its text goes to body.txt, the state
// gains a resume entry.
func (w *work) append(ch Chapter, text string) error {
	payload := append([]byte(text), chapterSeparator...)
	if _, err := w.body.Write(payload); err != nil {
		return err
	}
	w.state.Chapters = append(w.state.Chapters, resumeChapter{Title: ch.Title, URL: ch.URL, Size: int64(len(payload))})
	w.state.Bytes += int64(len(payload))
	return w.save()
}

// chapterTexts reads body.txt and splits it back into chapter texts.
func (w *work) chapterTexts() ([]string, error) {
	data, err := os.ReadFile(w.bodyPath)
	if err != nil {
		return nil, err
	}
	var texts []string
	offset := int64(0)
	for _, ch := range w.state.Chapters {
		end := offset + ch.Size
		if end > int64(len(data)) {
			return nil, fmt.Errorf("resume state is longer than the body file")
		}
		text := data[offset:end]
		text = bytes.TrimSuffix(text, chapterSeparator)
		texts = append(texts, string(text))
		offset = end
	}
	return texts, nil
}

// closeBody closes body.txt before assembly or discard.
func (w *work) closeBody() {
	if w.body != nil {
		w.body.Close()
		w.body = nil
	}
}

// assemble builds the output file from the fetched chapters and moves it into
// place atomically. It returns the final path.
func (w *work) assemble(dir, stem string) (string, error) {
	w.closeBody()
	texts, err := w.chapterTexts()
	if err != nil {
		return "", err
	}
	chapters := make([]chapterText, len(texts))
	for i, text := range texts {
		chapters[i] = chapterText{title: w.state.Chapters[i].Title, text: strings.TrimSpace(text)}
	}
	var payload []byte
	if w.state.Format == "txt" {
		payload = buildTXT(w.state.Title, w.state.Author, w.state.Intro, chapters)
	} else {
		book := &ebookmeta.EPUBBook{
			Metadata: ebookmeta.Metadata{
				Title:       w.state.Title,
				Authors:     authorsOf(w.state.Author),
				Languages:   []string{"zh"},
				Description: w.state.Intro,
			},
			BookID:   w.state.BookURL,
			Chapters: epubChapters(chapters),
		}
		var buf bytes.Buffer
		if err := ebookmeta.BuildEPUB(&buf, book); err != nil {
			return "", err
		}
		payload = buf.Bytes()
	}
	final := filepath.Join(dir, stem+"."+w.state.Format)
	temp, err := os.CreateTemp(dir, "."+stem+"-"+w.state.Format+"-*.tmp")
	if err != nil {
		return "", err
	}
	name := temp.Name()
	_, err = temp.Write(payload)
	if err == nil {
		err = temp.Sync()
	}
	if cerr := temp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, final)
	}
	if err != nil {
		os.Remove(name)
		return "", err
	}
	return final, nil
}

// authorsOf splits an author field on commas; a web novel usually has one.
func authorsOf(author string) []string {
	var out []string
	for _, a := range strings.Split(author, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// epubChapters converts fetched chapter texts into EPUB chapters: every line
// of the block-aware text is one paragraph.
func epubChapters(chapters []chapterText) []ebookmeta.EPUBChapter {
	var out []ebookmeta.EPUBChapter
	for _, ch := range chapters {
		ec := ebookmeta.EPUBChapter{Title: ch.title}
		for _, line := range strings.Split(ch.text, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				ec.Paragraphs = append(ec.Paragraphs, line)
			}
		}
		out = append(out, ec)
	}
	return out
}

// discard removes the work directory; the download is finished.
func (w *work) discard() error {
	w.closeBody()
	return os.RemoveAll(w.dir)
}
