package ebookmeta

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func buildTestBook(title string, chapters int, cover *Cover) *EPUBBook {
	b := &EPUBBook{
		Metadata: Metadata{
			Title:       title,
			Authors:     []string{"Ann Author", "Beth Author"},
			Languages:   []string{"zh"},
			Tags:        []string{"Fiction"},
			Description: "A story.\n\nSecond line.",
		},
		BookID:   "https://novels.example/book/1",
		Chapters: []EPUBChapter{},
		Cover:    cover,
	}
	for i := 1; i <= chapters; i++ {
		b.Chapters = append(b.Chapters, EPUBChapter{
			Title:      fmt.Sprintf("Chapter %d", i),
			Paragraphs: []string{fmt.Sprintf("Text of chapter %d.", i), "  ", "Second paragraph."},
		})
	}
	return b
}

func mustBuildEPUB(t *testing.T, book *EPUBBook) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := BuildEPUB(&buf, book); err != nil {
		t.Fatalf("BuildEPUB: %v", err)
	}
	return buf.Bytes()
}

func TestBuildEPUBRoundTrip(t *testing.T) {
	cover := &Cover{Data: pngData}
	data := mustBuildEPUB(t, buildTestBook("Round Trip", 3, cover))

	size := int64(len(data))
	format, err := Detect(bytes.NewReader(data), size)
	if err != nil || format != FormatEPUB {
		t.Fatalf("Detect: format=%q err=%v", format, err)
	}
	meta, err := epubHandler{}.read(bytes.NewReader(data), size)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if meta.Title != "Round Trip" {
		t.Errorf("title=%q", meta.Title)
	}
	if strings.Join(meta.Authors, ",") != "Ann Author,Beth Author" {
		t.Errorf("authors=%q", meta.Authors)
	}
	if strings.Join(meta.Languages, ",") != "zh" {
		t.Errorf("languages=%q", meta.Languages)
	}
	if strings.Join(meta.Tags, ",") != "Fiction" {
		t.Errorf("tags=%q", meta.Tags)
	}
	if !strings.HasPrefix(meta.Description, "A story.") {
		t.Errorf("description=%q", meta.Description)
	}
	got, err := epubHandler{}.cover(bytes.NewReader(data), size)
	if err != nil {
		t.Fatalf("cover: %v", err)
	}
	if !bytes.Equal(got.Data, pngData) || got.MediaType != "image/png" {
		t.Errorf("cover mismatch: type=%q len=%d", got.MediaType, len(got.Data))
	}

	b, err := openEPUB(bytes.NewReader(data), size)
	if err != nil {
		t.Fatalf("openEPUB: %v", err)
	}
	// Paragraphs extracted back equal the input, without the blank lines.
	ch1, err := readZipFile(b.file("OEBPS/Text/ch0001.xhtml"), maxPartSize)
	if err != nil {
		t.Fatalf("chapter file: %v", err)
	}
	paragraphs := regexp.MustCompile(`<p>(.*?)</p>`).FindAllStringSubmatch(string(ch1), -1)
	want := []string{"Text of chapter 1.", "Second paragraph."}
	if len(paragraphs) != len(want) {
		t.Fatalf("paragraphs=%d want %d", len(paragraphs), len(want))
	}
	for i, m := range paragraphs {
		if m[1] != want[i] {
			t.Errorf("paragraph %d=%q want %q", i, m[1], want[i])
		}
	}
}

func TestBuildEPUBZipLayout(t *testing.T) {
	data := mustBuildEPUB(t, buildTestBook("Layout", 2, nil))
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	first := zr.File[0]
	if first.Name != "mimetype" || first.Method != zip.Store {
		t.Fatalf("first entry %s method %v", first.Name, first.Method)
	}
	if len(first.Extra) != 0 {
		t.Errorf("mimetype carries an extra field: %x", first.Extra)
	}
	want := []string{"mimetype", "META-INF/container.xml", "OEBPS/style.css", "OEBPS/nav.xhtml", "OEBPS/toc.ncx"}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if len(names) < len(want) {
		t.Fatalf("entries=%v", names)
	}
	for i, name := range want {
		if names[i] != name {
			t.Errorf("entry %d=%s want %s", i, names[i], name)
		}
	}
	if names[len(names)-1] != "OEBPS/content.opf" {
		t.Errorf("last entry=%s want OEBPS/content.opf", names[len(names)-1])
	}
	// Every XML part is well-formed.
	for _, name := range names {
		if !strings.HasSuffix(name, ".xhtml") && !strings.HasSuffix(name, ".opf") && !strings.HasSuffix(name, ".ncx") && !strings.HasSuffix(name, ".xml") {
			continue
		}
		f, err := zr.Open(name)
		if err != nil {
			t.Fatalf("open %s: %v", name, err)
		}
		var v any
		if err := xml.NewDecoder(f).Decode(&v); err != nil {
			t.Errorf("%s is not well-formed: %v", name, err)
		}
		f.Close()
	}
}

func TestBuildEPUBCoverPageEntry(t *testing.T) {
	cover := &Cover{Data: jpegData, MediaType: "image/jpeg"}
	data := mustBuildEPUB(t, buildTestBook("With Cover", 1, cover))
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	for _, want := range []string{"OEBPS/images/cover.jpg", "OEBPS/cover.xhtml"} {
		if !slices.Contains(names, want) {
			t.Errorf("missing %s in %v", want, names)
		}
	}
	// The cover image is stored, not deflated.
	for _, f := range zr.File {
		if f.Name == "OEBPS/images/cover.jpg" && f.Method != zip.Store {
			t.Errorf("cover image method=%v", f.Method)
		}
	}
}

func TestBuildEPUBDeterministic(t *testing.T) {
	book := buildTestBook("Determinism", 5, &Cover{Data: pngData})
	a := mustBuildEPUB(t, book)
	b := mustBuildEPUB(t, buildTestBook("Determinism", 5, &Cover{Data: pngData}))
	if !bytes.Equal(a, b) {
		t.Errorf("two builds differ (%d vs %d bytes)", len(a), len(b))
	}
	// A different BookID changes the package identifier.
	other := buildTestBook("Determinism", 5, nil)
	other.BookID = "https://novels.example/book/2"
	if bytes.Equal(a, mustBuildEPUB(t, other)) {
		t.Error("different BookID produced identical bytes")
	}
}

func TestBuildEPUBEscapesUntrustedText(t *testing.T) {
	book := &EPUBBook{
		Metadata: Metadata{
			Title:       "A & B <C> \x01book\u202Eexe",
			Authors:     []string{"\u200EX Author"},
			Description: "& < > \" control \x00 gone",
		},
		BookID: "https://novels.example/book/3",
		Chapters: []EPUBChapter{{
			Title:      "1 <intro> & \x02",
			Paragraphs: []string{"<p>&amp; stays escaped: 1 < 2 \x03"},
		}},
	}
	data := mustBuildEPUB(t, book)
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	for _, name := range []string{"OEBPS/content.opf", "OEBPS/nav.xhtml", "OEBPS/Text/ch0001.xhtml", "OEBPS/toc.ncx"} {
		f, err := zr.Open(name)
		if err != nil {
			t.Fatalf("open %s: %v", name, err)
		}
		body, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for _, raw := range []string{"\x00", "\x01", "\x02", "\x03"} {
			if bytes.Contains(body, []byte(raw)) {
				t.Errorf("%s carries a raw control byte", name)
			}
		}
	}
}

func TestBuildEPUBErrors(t *testing.T) {
	cases := []struct {
		name string
		edit func(*EPUBBook)
		want string
	}{
		{"no chapters", func(b *EPUBBook) { b.Chapters = nil }, "has no chapters"},
		{"empty title", func(b *EPUBBook) { b.Metadata.Title = " \t " }, "has no title"},
		{"no BookID", func(b *EPUBBook) { b.BookID = "" }, "has no BookID"},
		{"empty chapter", func(b *EPUBBook) { b.Chapters[0].Paragraphs = []string{"  "} }, "has no text"},
		{"bad cover", func(b *EPUBBook) { b.Cover = &Cover{Data: []byte("not an image")} }, "JPEG, PNG, GIF or WebP"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			book := buildTestBook("Errors", 1, nil)
			c.edit(book)
			var buf bytes.Buffer
			err := BuildEPUB(&buf, book)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err=%v want it to contain %q", err, c.want)
			}
		})
	}
	if err := BuildEPUB(&bytes.Buffer{}, nil); err == nil {
		t.Error("nil book: no error")
	}
}
