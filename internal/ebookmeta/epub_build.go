package ebookmeta

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"time"
)

// EPUBBook holds everything a new EPUB file is written from. The strings are
// untrusted site text: BuildEPUB cleans and escapes every field before it
// reaches the XML.
type EPUBBook struct {
	// Metadata carries Title, Authors, Languages, Tags and Description.
	Metadata Metadata
	// BookID is the stable identifier of the book at its source, normally a
	// URL. The package's unique identifier derives from it, so a re-download
	// of the same book keeps its identity.
	BookID string
	// Cover is optional. MediaType may be empty; the data is sniffed.
	Cover *Cover
	// Chapters must hold at least one chapter.
	Chapters []EPUBChapter
}

// EPUBChapter is one chapter: a title and the paragraph texts.
type EPUBChapter struct {
	Title      string
	Paragraphs []string
}

// buildModified is the fixed dcterms:modified value of every build, so
// rebuilding the same book produces byte-identical files; the file system
// mtime carries the real time. Zip entries carry no timestamp at all (a zero
// MS-DOS time), which the existing rewrite path does too.
var buildModified = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// BuildEPUB writes book to dst as a complete EPUB 3 file with EPUB 2
// fallbacks (toc.ncx and a legacy cover mark), readable by Detect, ReadFile
// and Kindle delivery.
func BuildEPUB(dst io.Writer, book *EPUBBook) error {
	if book == nil {
		return fmt.Errorf("no book to write")
	}
	if len(book.Chapters) == 0 {
		return fmt.Errorf("book %q has no chapters", book.Metadata.Title)
	}
	if book.BookID == "" {
		return fmt.Errorf("book %q has no BookID", book.Metadata.Title)
	}
	b := &epubBuilder{book: book}
	b.clean()
	if b.meta.Title == "" {
		return fmt.Errorf("book has no title")
	}
	for i, ch := range b.chapter {
		if len(ch.Paragraphs) == 0 {
			return fmt.Errorf("chapter %d (%q) has no text", i+1, ch.Title)
		}
	}
	if book.Cover != nil && len(book.Cover.Data) > 0 {
		if err := checkCover(book.Cover); err != nil {
			return err
		}
		b.cover = book.Cover
	}
	b.plan()
	var buf bytes.Buffer
	if err := b.write(&buf); err != nil {
		return err
	}
	_, err := dst.Write(buf.Bytes())
	return err
}

type epubBuilder struct {
	book     *EPUBBook
	meta     Metadata
	cover    *Cover
	chapter  []EPUBChapter
	lang     string
	uuid     string
	entries  []epubEntry // in zip order, after mimetype
	manifest []string    // manifest items, one per line
	spine    []string    // idref lines
}

// epubEntry is one zip entry with its fixed header. The data is deflated
// unless stored says otherwise.
type epubEntry struct {
	name   string
	data   []byte
	stored bool
}

// clean copies the book's fields through the untrusted-text cleaners.
func (b *epubBuilder) clean() {
	m := b.book.Metadata
	m.Title = CleanLine(m.Title)
	m.TitleSort = CleanLine(m.TitleSort)
	m.Publisher = CleanLine(m.Publisher)
	m.Series = CleanLine(m.Series)
	m.Description = CleanText(m.Description)
	m.Authors = cleanStrings(m.Authors)
	m.Languages = cleanStrings(m.Languages)
	m.Tags = cleanStrings(m.Tags)
	b.meta = m
	b.lang = "und"
	if len(m.Languages) > 0 && m.Languages[0] != "" {
		b.lang = m.Languages[0]
	}
	b.uuid = uuid5(b.book.BookID)
	b.chapter = make([]EPUBChapter, len(b.book.Chapters))
	for i, ch := range b.book.Chapters {
		out := EPUBChapter{Title: CleanLine(ch.Title)}
		for _, p := range ch.Paragraphs {
			if p = CleanLine(p); p != "" {
				out.Paragraphs = append(out.Paragraphs, p)
			}
		}
		b.chapter[i] = out
	}
}

func cleanStrings(in []string) []string {
	var out []string
	for _, s := range in {
		if s = CleanLine(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// plan fixes the zip layout: entry order, manifest and spine. Chapters are
// named ch0001.xhtml and up, so chapter order is the file order.
func (b *epubBuilder) plan() {
	b.entries = append(b.entries,
		epubEntry{name: "META-INF/container.xml", data: []byte(buildContainer)},
		epubEntry{name: "OEBPS/style.css", data: []byte(buildCSS)},
	)
	if b.cover != nil {
		name := "OEBPS/images/cover" + b.cover.Ext()
		b.entries = append(b.entries, epubEntry{name: name, data: b.cover.Data, stored: true})
		b.entries = append(b.entries, epubEntry{name: "OEBPS/cover.xhtml", data: []byte(b.coverPage(name))})
		b.manifest = append(b.manifest,
			`    <item id="cover-image" href="images/cover`+b.cover.Ext()+`" media-type="`+b.cover.MediaType+`" properties="cover-image"/>`,
			`    <item id="cover-page" href="cover.xhtml" media-type="application/xhtml+xml"/>`)
		b.spine = append(b.spine, `    <itemref idref="cover-page"/>`)
	}
	b.entries = append(b.entries,
		epubEntry{name: "OEBPS/nav.xhtml", data: []byte(b.nav())},
		epubEntry{name: "OEBPS/toc.ncx", data: []byte(b.ncx())},
	)
	b.manifest = append(b.manifest,
		`    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>`,
		`    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>`,
		`    <item id="css" href="style.css" type="text/css"/>`)
	b.spine = append(b.spine, `    <itemref idref="nav"/>`)
	for i := range b.chapter {
		name := fmt.Sprintf("OEBPS/Text/ch%04d.xhtml", i+1)
		b.entries = append(b.entries, epubEntry{name: name, data: []byte(b.chapterPage(i))})
		id := fmt.Sprintf("ch%04d", i+1)
		b.manifest = append(b.manifest,
			`    <item id="`+id+`" href="Text/`+id+`.xhtml" media-type="application/xhtml+xml"/>`)
		b.spine = append(b.spine, `    <itemref idref="`+id+`"/>`)
	}
	b.entries = append(b.entries, epubEntry{name: "OEBPS/content.opf", data: []byte(b.opf())})
}

// write emits the zip. mimetype goes first, stored, with a fixed header, so
// the signature sits at a fixed offset (OCF 3.0 4.3); everything else is
// deflated with a fixed timestamp.
func (b *epubBuilder) write(dst io.Writer) error {
	zw := zip.NewWriter(dst)
	if err := writeMimetype(zw, nil); err != nil {
		return err
	}
	for _, e := range b.entries {
		method := zip.Deflate
		if e.stored {
			method = zip.Store
		}
		fh := &zip.FileHeader{Name: e.name, Method: method}
		w, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		if _, err := w.Write(e.data); err != nil {
			return err
		}
	}
	return zw.Close()
}

const buildContainer = `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>
`

const buildCSS = `body { margin: 5%; }
h2 { font-size: 1.2em; margin: 1em 0; }
p { text-indent: 2em; margin: 0.2em 0; }
`

func (b *epubBuilder) opf() string {
	var s []string
	s = append(s, `<?xml version="1.0" encoding="UTF-8"?>`,
		`<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="pub-id" xml:lang="`+escAttr(b.lang)+`">`,
		`  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">`,
		`    <dc:identifier id="pub-id">urn:uuid:`+b.uuid+`</dc:identifier>`,
		`    <dc:title>`+escText(b.meta.Title)+`</dc:title>`)
	for _, a := range b.meta.Authors {
		s = append(s, `    <dc:creator>`+escText(a)+`</dc:creator>`)
	}
	s = append(s, `    <dc:language>`+escText(b.lang)+`</dc:language>`)
	if b.meta.Publisher != "" {
		s = append(s, `    <dc:publisher>`+escText(b.meta.Publisher)+`</dc:publisher>`)
	}
	for _, t := range b.meta.Tags {
		s = append(s, `    <dc:subject>`+escText(t)+`</dc:subject>`)
	}
	if b.meta.Description != "" {
		s = append(s, `    <dc:description>`+escText(b.meta.Description)+`</dc:description>`)
	}
	if b.meta.Series != "" {
		s = append(s, `    <meta property="belongs-to-collection" id="coll">`+escText(b.meta.Series)+`</meta>`,
			`    <meta refines="#coll" property="collection-type">series</meta>`)
	}
	s = append(s,
		`    <meta property="dcterms:modified">`+buildModified.Format("2006-01-02T15:04:05Z")+`</meta>`)
	if b.cover != nil {
		s = append(s, `    <meta name="cover" content="cover-image"/>`)
	}
	s = append(s, `  </metadata>`, `  <manifest>`)
	s = append(s, b.manifest...)
	s = append(s, `  </manifest>`, `  <spine toc="ncx">`)
	s = append(s, b.spine...)
	s = append(s, `  </spine>`, `</package>`)
	return strings.Join(s, "\n") + "\n"
}

// coverPage renders the cover image as a full-page SVG wrapper, so no image
// size has to be known.
func (b *epubBuilder) coverPage(image string) string {
	title := escText(b.meta.Title)
	return `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="` + escAttr(b.lang) + `">
  <head><title>` + title + `</title><link rel="stylesheet" type="text/css" href="style.css"/></head>
  <body style="text-align:center; margin:0; padding:0;">
    <div style="page-break-after:always;">
      <svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="100%" height="100%" preserveAspectRatio="xMidYMid meet" version="1.1" viewBox="0 0 1000 1500">
        <image width="1000" height="1500" xlink:href="` + escAttr(image[strings.LastIndex(image, "OEBPS/")+len("OEBPS/"):]) + `"/>
      </svg>
    </div>
  </body>
</html>
`
}

func (b *epubBuilder) nav() string {
	var s []string
	s = append(s, `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="`+escAttr(b.lang)+`">
  <head><title>`+escText(b.meta.Title)+`</title><link rel="stylesheet" type="text/css" href="style.css"/></head>
  <body>
    <nav epub:type="toc" id="toc">
      <h2>`+escText(b.meta.Title)+`</h2>
      <ol>`)
	if b.cover != nil {
		s = append(s, `        <li><a href="cover.xhtml">Cover</a></li>`)
	}
	for i, ch := range b.chapter {
		s = append(s, `        <li><a href="Text/ch`+padIndex(i+1)+`.xhtml">`+escText(chapterTitle(ch, i))+`</a></li>`)
	}
	s = append(s, `      </ol>`, `    </nav>`, `  </body>`, `</html>`)
	return strings.Join(s, "\n") + "\n"
}

func (b *epubBuilder) ncx() string {
	var s []string
	s = append(s, `<?xml version="1.0" encoding="UTF-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <head>
    <meta name="dtb:uid" content="urn:uuid:`+b.uuid+`"/>
    <meta name="dtb:depth" content="1"/>
    <meta name="dtb:totalPageCount" content="0"/>
    <meta name="dtb:maxPageNumber" content="0"/>
  </head>
  <docTitle><text>`+escText(b.meta.Title)+`</text></docTitle>
  <navMap>`)
	// The nav document is playOrder 1; chapters start at 2.
	for i, ch := range b.chapter {
		n := i + 2
		s = append(s, `    <navPoint id="navpoint-`+padIndex(i+1)+`" playOrder="`+fmt.Sprint(n)+`">`,
			`      <navLabel><text>`+escText(chapterTitle(ch, i))+`</text></navLabel>`,
			`      <content src="Text/ch`+padIndex(i+1)+`.xhtml"/>`,
			`    </navPoint>`)
	}
	s = append(s, `  </navMap>`, `</ncx>`)
	return strings.Join(s, "\n") + "\n"
}

func (b *epubBuilder) chapterPage(i int) string {
	ch := b.chapter[i]
	var s []string
	s = append(s, `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xml:lang="`+escAttr(b.lang)+`">
  <head><title>`+escText(chapterTitle(ch, i))+`</title><link rel="stylesheet" type="text/css" href="../style.css"/></head>
  <body>
    <h2>`+escText(chapterTitle(ch, i))+`</h2>`)
	for _, p := range ch.Paragraphs {
		s = append(s, `    <p>`+escText(p)+`</p>`)
	}
	s = append(s, `  </body>`, `</html>`)
	return strings.Join(s, "\n") + "\n"
}

// chapterTitle falls back to a generated heading when a chapter came without
// a title.
func chapterTitle(ch EPUBChapter, i int) string {
	if t := strings.TrimSpace(ch.Title); t != "" {
		return t
	}
	return fmt.Sprintf("Chapter %d", i+1)
}

func padIndex(i int) string { return fmt.Sprintf("%04d", i) }

// uuid5 returns an RFC 4122 version 5 UUID (SHA-1, URL namespace) for id, so
// the same BookID always yields the same package identifier.
func uuid5(id string) string {
	// The RFC 4122 namespace for URLs.
	ns, _ := hex.DecodeString("6ba7b8119dad11d180b400c04fd430c8")
	h := sha1.New()
	h.Write(ns)
	h.Write([]byte(id))
	sum := h.Sum(nil)
	sum[6] = sum[6]&0x0f | 0x50
	sum[8] = sum[8]&0x3f | 0x80
	hx := hex.EncodeToString(sum)
	return strings.Join([]string{hx[0:8], hx[8:12], hx[12:16], hx[16:20], hx[20:32]}, "-")
}
