# Book-source rules

A book source is one JSON file in `~/.config/zlib/novel/` (see
`zlib novel source path`). The file stem is its id. Field names follow the
book-source format used by the legado reader for the supported subset; any
other field fails validation with the field named. The repository ships a
schema example at `internal/novel/testdata/example-source.json`.

Validate without network: `zlib novel source validate <file.json>`.
Test live: `zlib novel source check <id> --query "<keyword>"`.

## Fields

| Field | Meaning |
| --- | --- |
| `bookSourceUrl` | Required. The site's base URL; every request stays on this host plus `hosts`. |
| `bookSourceName` | Required. Display name. |
| `enabled` | `false` skips the source. |
| `charset` | Site encoding: `gbk`, `big5`, `utf-8`, ... `auto` (default) tries the HTTP header, the `<meta>` tag, a UTF-8 check, then GB18030. |
| `delayMs` | Wait between requests to the site; clamped to 200 ms minimum, 60 s maximum; default 1000. |
| `hosts` | Extra allowed hostnames (bare hostnames only) for chapter, cover or TOC links. |
| `searchUrl` | Optional. `url` with `{{key}}` and `{{page}}`, `method` `get` (default) or `post`, `body` for posts. The keyword is percent-encoded in the source's charset. Without it the source supports URL downloads only. |
| `ruleSearch` | Required with `searchUrl`. `bookList` selects each result item; `name` and `bookUrl` are required; optional `author`, `intro`, `coverUrl`, `lastChapter`. |
| `ruleBookInfo` | Optional. `name`, `author`, `intro`, `coverUrl` on the book page; `tocUrl` when the chapter list is on another page. Empty fields fall back to the search hit. |
| `ruleToc` | Required. `chapterList`, `chapterName`, `chapterUrl`; optional `nextTocUrl` (paginated TOC) and `reverse: true` (site lists newest first). Duplicate chapter URLs keep the last occurrence. |
| `ruleContent` | Required. `content`; optional `remove` (selectors deleted before extraction), `replace` (array of `{"pattern", "replacement"}` regexps applied to the joined chapter text) and `nextContentUrl` (chapters split over pages). |

Rejected outright: JavaScript rule steps (`*Js`), JSONPath and XPath syntax,
login fields, cookie jars, VIP or paid-chapter markers, custom request
headers.

## Rule grammar

A rule is one step as a string, or an array of steps:

| Step | Meaning |
| --- | --- |
| `css:<selector>` | Select nodes below the context; value = block-aware text of each match. |
| `css:<selector>@<attr>` | The match's attribute (`href`, `src`, `data-url`, ...). |
| `@<attr>` | The context node's own attribute. |
| `text` | The context's block-aware text. |
| `re:<pattern>` | A Go regexp on the previous step's output; on the page source as the first step. The value is the first capture group, or the whole match. |
| `re:<pattern>@<group>` | Same, returning the named capture group. |

Rules: a `css:` step must be the first step; `text` and bare `@attr` follow a
selector or stand alone against the context node; `re:` steps may chain.
Pipeline examples:

- `["css:.result-item h3 a@href", "re:/book/(\\d+)"]` — the id from each link.
- `["css:.title", "text"]` — the item titles.

Text extraction turns block elements and `<br>` into line breaks, skips
`script`, `style`, `noscript` and `template`, trims lines and collapses blank
ones. Entities decode (`&amp;` becomes `&`).

## Writing selectors for a new site

1. Fetch one search page, one book page, one TOC page and one chapter page in
   a browser and read their markup.
2. Pick the narrowest stable selector for each list (`#chapters li a` beats
   `a`), and a `remove` list for ads, share bars and scripts inside the
   content element.
3. Write the file, then run `zlib novel source validate`, then
   `zlib novel source check <id> --query "<word>"` — it exercises search, book
   page, TOC and the first chapter in one command and prints each stage.
4. A short first chapter (the check warns under 100 characters) usually means
   `ruleContent.content` matched a wrapper element; narrow it and re-check.

## Limits the engine enforces

One request to a site at a time, spaced `delayMs`; honest `zlib-novel`
User-Agent; no cookies or custom headers; redirects stay on one host and
scheme; 4 MiB per response, 2000 chapters and 64 MiB per book by default;
three consecutive chapter failures stop a download; downloads resume from a
`<stem>.novelpart/` directory next to the target.
