# Web novels

[README](../README.md) · [Commands](usage.md) · [MCP server](mcp.md)

`zlib novel` downloads free-to-read web novels from user-maintained book-source
rule files and assembles them as EPUB (default) or TXT. It needs no Z-Library
session and no login anywhere: the rules only reach anonymous, publicly
readable pages. When a site answers 403 or 429, zlib stops with the network
exit code instead of trying to get around the refusal.

This feature is independent of Z-Library: Z-Library catalogs published books,
while these rule files cover whatever site you point them at.

## Book sources

A book source is one JSON file in the sources directory:

```sh
zlib novel source path     # ~/.config/zlib/novel
```

The file stem is the source id used by `--source` (`example.json` becomes
`example`). Field names follow the book-source format used by the legado
reader for the supported subset, so a legado source can be ported by trimming
the fields zlib does not implement. Anything unsupported is rejected by name,
never ignored silently.

The repository ships one schema example:
[internal/novel/testdata/example-source.json](../internal/novel/testdata/example-source.json).
Copy it, rename it to your source id, and replace the selectors and URLs with
your site's. Check it before use:

```sh
zlib novel source validate ./mysite.json       # schema check, no network
zlib novel source check mysite --query "love"  # live run: search, book page, TOC, first chapter
zlib novel search "love" --source mysite
zlib novel download "https://mysite.example/book/42" --source mysite
```

## Schema

| Field | Meaning |
| --- | --- |
| `bookSourceUrl` | Required. The site's base URL; every request stays on this host plus `hosts`. |
| `bookSourceName` | Required. Display name. |
| `enabled` | `false` skips the source. |
| `charset` | The site encoding, for example `gbk`, `big5` or `utf-8`. `auto` (the default) uses the HTTP header, then the `<meta>` tag, then a UTF-8 check, then GB18030. |
| `delayMs` | Wait between two requests to the site, clamped to 200 ms at the bottom and 60 s at the top. Default 1000. |
| `hosts` | Extra hostnames allowed for chapter or cover URLs. Bare hostnames only. |
| `searchUrl` | Optional. `url` template with `{{key}}` and `{{page}}`, `method` `get` (default) or `post`, `body` for posts. The keyword is percent-encoded in the source's charset. |
| `ruleSearch` | Required with `searchUrl`: `bookList` (a CSS selector listing result items), then per item `name`, `bookUrl`, and optional `author`, `intro`, `coverUrl`, `lastChapter`. |
| `ruleBookInfo` | Optional. `name`, `author`, `intro`, `coverUrl` on the book page, and `tocUrl` when the chapter list lives on a separate page. |
| `ruleToc` | Required. `chapterList`, `chapterName`, `chapterUrl`, optional `nextTocUrl` for paginated tables of contents and `reverse` when the site lists chapters last-first. Duplicate URLs keep the last occurrence, so a latest-chapters teaser cannot scramble the order. |
| `ruleContent` | Required. `content`, optional `remove` (selectors dropped before extraction, such as ads), optional `replace` (an array of `{"pattern", "replacement"}` Go regexps applied to the extracted chapter text, for watermarks and boilerplate a selector cannot reach) and `nextContentUrl` for chapters split over pages. |

No other fields are accepted: JavaScript rule steps, login, cookie jars and
VIP/paid markers all fail the source with the offending field named.

## Rules

A rule is one step written as a string, or an array of steps:

| Step | Meaning |
| --- | --- |
| `css:<selector>` | Select nodes below the context; the value is the match's block-aware text. |
| `css:<selector>@<attr>` | The match's attribute, usually `href` or `src`. |
| `@<attr>` | The context node's own attribute. |
| `text` | The context's text. |
| `re:<pattern>` and `re:<pattern>@<group>` | A regexp applied to the previous step's output, or to the page source as the first step. |

A `css:` selector must be the first step. Text extracted from a page turns
block elements and `<br>` into line breaks, skips `script` and `style`, and
collapses blank lines.

## Download behaviour

- One request to a site at a time, spaced by `delayMs`, with an honest
  `zlib-novel` User-Agent, no cookies and no custom headers.
- Redirects are followed within one host and scheme only; a redirect elsewhere
  is refused.
- A response is capped at 4 MiB, a book at 2000 chapters and 64 MiB of text
  (`--max-chapters`, `--max-mb`). A capped run still writes a usable file and
  reports `complete: false`.
- Three chapters failing in a row stop the run instead of hammering a broken
  site.
- Downloads are resumable: state lives in a `<stem>.novelpart/` directory next
  to the target, and rerunning the same command fetches the missing chapters.
  On success the directory is removed and the file is assembled atomically.
- A completed download replaced by a rerun picks up chapters published since,
  as long as the earlier chapter list is still a prefix of the fresh one.
- The EPUB carries the book's title, authors, intro and a deterministic
  identifier, so Kindle delivery, WeRead import and `zlib meta` all work on
  the result ([Kindle](kindle.md), [WeRead](weread.md), [Metadata](metadata.md)).

## MCP tools

The MCP server exposes the same two tools as the CLI:
[`search_novels`](mcp.md#tools) (read-only) and `download_novel` (behind
`--read-only` and `--disable-download` like the other write tools). Neither
touches the Z-Library session, so they work on a server that is not signed in.
