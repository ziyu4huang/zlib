package novel

import (
	"strings"
)

// buildTXT renders a downloaded book as plain text: a short header, then the
// chapters. Paragraph breaks from the source markup become blank lines.
func buildTXT(title, author, intro string, chapters []chapterText) []byte {
	var b strings.Builder
	b.WriteString(title)
	b.WriteString("\n")
	if author != "" {
		b.WriteString(author)
		b.WriteString("\n")
	}
	if intro != "" {
		b.WriteString("\n")
		b.WriteString(strings.ReplaceAll(intro, "\n", " "))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	for i, ch := range chapters {
		b.WriteString(ch.title)
		b.WriteString("\n\n")
		b.WriteString(strings.ReplaceAll(ch.text, "\n", "\n\n"))
		b.WriteString("\n\n")
		if i < len(chapters)-1 {
			b.WriteString("----------\n\n")
		}
	}
	return []byte(b.String())
}

// chapterText is one assembled chapter for the file builders.
type chapterText struct {
	title string
	text  string
}
