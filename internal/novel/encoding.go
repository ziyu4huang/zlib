package novel

import (
	"bytes"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

// defaultCharset is what an undeclared or undetectable page is assumed to be,
// checked against a valid-UTF-8 test first.
const fallbackCharset = "gb18030"

// decodeText turns raw bytes into text. declared is the source file's charset
// setting: empty or "auto" detects, anything else is used as-is and wins.
// headerCharset is the charset parameter of the HTTP Content-Type header.
func decodeText(body []byte, headerCharset, declared string) (string, error) {
	name := declared
	if name == "" || strings.EqualFold(name, "auto") {
		name = headerCharset
	}
	if name == "" || strings.EqualFold(name, "auto") {
		name = metaCharset(string(body))
	}
	if name == "" || strings.EqualFold(name, "auto") {
		if utf8.Valid(body) {
			return string(body), nil
		}
		name = fallbackCharset
	}
	enc, err := encoderFor(name)
	if err != nil {
		return "", err
	}
	text, err := enc.NewDecoder().Bytes(body)
	if err != nil {
		return "", fmt.Errorf("page is not valid %s: %w", name, err)
	}
	return string(text), nil
}

// encoderFor resolves a charset name to a decoder. The GBK family is decoded
// as GB18030, a superset of GBK and GB2312.
func encoderFor(name string) (encoding.Encoding, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "gbk", "gb2312", "gb18030", "gb_2312", "csgb2312":
		return simplifiedchinese.GB18030, nil
	case "":
		return unicode.UTF8, nil
	}
	enc, err := htmlindex.Get(strings.TrimSpace(name))
	if err != nil {
		return nil, fmt.Errorf("unknown charset %q (declare a standard charset name)", name)
	}
	return enc, nil
}

// encodeQueryValue percent-encodes a search keyword in the source's charset,
// so a GBK site receives GBK bytes and a UTF-8 site receives UTF-8 bytes.
// Runes the charset cannot represent become '?' instead of an error: a
// keyword that a site cannot search is the site's answer to report, not a
// download failure.
func encodeQueryValue(s string, enc encoding.Encoding) string {
	if enc == nil {
		return url.QueryEscape(s)
	}
	data, err := enc.NewEncoder().Bytes([]byte(s))
	if err != nil {
		return url.QueryEscape(s)
	}
	return url.QueryEscape(string(data))
}

// contentTypeName extracts the charset parameter of a Content-Type header
// value.
func contentTypeName(contentType string) string {
	for _, part := range strings.Split(contentType, ";") {
		part = strings.TrimSpace(part)
		if value, ok := strings.CutPrefix(part, "charset="); ok {
			return strings.Trim(value, "\" \t")
		}
	}
	return ""
}

// looksBinary reports whether body carries a UTF-16 byte-order mark or a
// suspicious number of NUL bytes, which the HTML parser cannot read.
func looksBinary(body []byte) bool {
	if bytes.HasPrefix(body, []byte{0xFE, 0xFF}) || bytes.HasPrefix(body, []byte{0xFF, 0xFE}) {
		return true
	}
	nul := 0
	for _, b := range body[:min(len(body), 512)] {
		if b == 0 {
			nul++
		}
	}
	return nul > 16
}
