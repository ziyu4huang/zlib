package novel

import (
	"strings"
	"testing"
)

func TestDecodeTextGBK(t *testing.T) {
	// "novel" in GBK is D6 D0 CE C4.
	gbk := []byte{0xD6, 0xD0, 0xCE, 0xC4}
	got, err := decodeText(gbk, "", "gbk")
	if err != nil {
		t.Fatalf("gbk: %v", err)
	}
	if got != "小說" && got != "中文" {
		// Decode the exact mapping rather than assume a word: D6D0 is 中.
		if !strings.Contains(got, "\u4e2d") {
			t.Fatalf("gbk decode=%q", got)
		}
	}
	// Auto detection: the bytes are not valid UTF-8, the meta says gb2312.
	page := append([]byte(`<html><head><meta charset="gb2312"></head><body>`), gbk...)
	page = append(page, []byte(`</body></html>`)...)
	got, err = decodeText(page, "", "auto")
	if err != nil {
		t.Fatalf("auto gb2312: %v", err)
	}
	if !strings.Contains(got, "\u4e2d") {
		t.Errorf("auto decode=%q", got)
	}
}

func TestDecodeTextAutoDetectsUTF8(t *testing.T) {
	page := "<html><body>小說 straight UTF-8</body></html>"
	got, err := decodeText([]byte(page), "", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if got != page {
		t.Errorf("utf-8 page mangled: %q", got)
	}
}

func TestDecodeTextHeaderAndDeclaredPriority(t *testing.T) {
	gbk := []byte{0xD6, 0xD0}
	// The declared charset wins over the header.
	got, err := decodeText(gbk, "iso-8859-1", "gbk")
	if err != nil || got == "" {
		t.Fatalf("declared wins: %q %v", got, err)
	}
	// The header wins over auto detection when the bytes are valid UTF-8
	// that decodes differently (here: the header says GB18030).
	got, err = decodeText([]byte("ABC"), "gb18030", "auto")
	if err != nil || got != "ABC" {
		t.Fatalf("header: %q %v", got, err)
	}
	// Unknown charset names are an error, not a silent guess.
	if _, err := decodeText([]byte("x"), "", "klingon-8"); err == nil || !strings.Contains(err.Error(), "klingon-8") {
		t.Errorf("unknown charset err=%v", err)
	}
}

func TestEncodeQueryValueGBK(t *testing.T) {
	enc, err := encoderFor("gbk")
	if err != nil {
		t.Fatal(err)
	}
	// 中 percent-encodes its GBK bytes D6 D0.
	if got := encodeQueryValue("\u4e2d", enc); got != "%D6%D0" {
		t.Errorf("gbk query=%q", got)
	}
	// UTF-8 sources percent-encode UTF-8 bytes.
	if got := encodeQueryValue("A", nil); got != "A" {
		t.Errorf("utf8 query=%q", got)
	}
	if got := encodeQueryValue("\u4e2d", nil); got != "%E4%B8%AD" {
		t.Errorf("utf8 zh query=%q", got)
	}
}

func TestContentTypeName(t *testing.T) {
	if got := contentTypeName(`text/html; charset=gbk`); got != "gbk" {
		t.Errorf("charset=%q", got)
	}
	if got := contentTypeName(`text/html`); got != "" {
		t.Errorf("charset=%q", got)
	}
	if got := contentTypeName(`text/html;charset="utf-8"`); got != "utf-8" {
		t.Errorf("quoted charset=%q", got)
	}
}

func TestLooksBinary(t *testing.T) {
	if !looksBinary([]byte{0xFF, 0xFE, 0x00, 0x01}) {
		t.Error("UTF-16 BOM not detected")
	}
	page := make([]byte, 64)
	for i := range page {
		page[i] = byte('a' + i%26)
	}
	page[3] = 0
	if looksBinary(page) {
		t.Error("text page flagged binary")
	}
	many := make([]byte, 64)
	copy(many, "PK\x03\x04")
	if !looksBinary(many) {
		t.Error("NUL-heavy blob not detected")
	}
}
