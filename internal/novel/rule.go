// Package novel downloads free-to-read web novels described by user-supplied
// book-source rule files. It fetches anonymous, publicly readable pages only
// and never imports the Z-Library session.
package novel

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

// The rule grammar. A rule in a source file is one step written as a string,
// or an array of steps (a pipeline):
//
//	css:<selector>          select nodes below the context; each match's
//	                        value is its block-aware text
//	css:<selector>@<attr>   each match's attribute
//	@<attr>                 the context node's own attribute
//	text                    the context's block-aware text
//	re:<pattern>[@<group>]  a regexp applied to the previous step's output,
//	                        or to the page source as the first step; the value
//	                        is the named group, else the first group, else
//	                        the whole match
//
// A value step (text, @attr, css:...@attr, re:) turns the subject into
// strings, so a css: selector may only be the first step.
type stepKind int

const (
	stepCSS stepKind = iota
	stepText
	stepAttr
	stepRegex
)

type ruleStep struct {
	kind  stepKind
	sel   cascadia.Selector // css: selector
	attr  string            // attribute name of a css:...@attr or @attr step
	re    *regexp.Regexp    // re: pattern
	group string            // re: named capture group, "" = first group
}

// rule is a parsed rule: a fixed pipeline of steps.
type rule struct {
	steps []ruleStep
	raw   string
}

// UnmarshalJSON parses a rule from a JSON string or array of strings.
func (r *rule) UnmarshalJSON(data []byte) error {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	var parts []string
	switch t := v.(type) {
	case string:
		parts = []string{t}
	case []any:
		for i, item := range t {
			s, ok := item.(string)
			if !ok {
				return fmt.Errorf("step %d: not a string", i)
			}
			parts = append(parts, s)
		}
	default:
		return fmt.Errorf("must be a string or an array of strings")
	}
	parsed, err := parseSteps(parts)
	if err != nil {
		return err
	}
	*r = parsed
	return nil
}

// ParseRule parses a single-step rule string, for validation and tests.
func ParseRule(s string) (*rule, error) {
	r, err := parseSteps([]string{s})
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// parseSteps parses the pipeline. Rejections name the offending step.
func parseSteps(parts []string) (rule, error) {
	var r rule
	if len(parts) == 0 {
		return r, fmt.Errorf("empty rule")
	}
	lastKind := stepKind(-1)
	for i, part := range parts {
		step, kind, err := parseStep(strings.TrimSpace(part))
		if err != nil {
			return r, fmt.Errorf("step %d (%q): %w", i, part, err)
		}
		step.kind = kind
		switch kind {
		case stepCSS:
			if lastKind != stepKind(-1) {
				return r, fmt.Errorf("step %d (%q): a css: selector must come first", i, part)
			}
		case stepText, stepAttr:
			// As the first step a bare text or @attr rule reads the context
			// node the caller supplies (a list item); later it reads the
			// selector's matches.
			if lastKind != stepCSS && lastKind != stepKind(-1) {
				return r, fmt.Errorf("step %d (%q): text and attribute steps must follow a css: selector", i, part)
			}
		case stepRegex:
			if lastKind != stepCSS && lastKind != stepKind(-1) && lastKind != stepRegex {
				// re: may open a rule (against the page source) or follow
				// another value step.
				return r, fmt.Errorf("step %d (%q): this step cannot follow step %d", i, part, i-1)
			}
		}
		lastKind = kind
		r.steps = append(r.steps, step)
		r.raw = part
	}
	return r, nil
}

func parseStep(part string) (ruleStep, stepKind, error) {
	switch {
	case part == "text":
		return ruleStep{}, stepText, nil
	case part == "":
		return ruleStep{}, stepCSS, fmt.Errorf("empty step")
	case strings.HasPrefix(part, "css:"):
		return parseCSSStep(strings.TrimPrefix(part, "css:"))
	case strings.HasPrefix(part, "re:"):
		return parseRegexStep(strings.TrimPrefix(part, "re:"))
	case strings.HasPrefix(part, "@"):
		name := strings.TrimPrefix(part, "@")
		if name == "" {
			return ruleStep{}, stepAttr, fmt.Errorf("empty attribute name")
		}
		return ruleStep{attr: name}, stepAttr, nil
	}
	return ruleStep{}, stepCSS, fmt.Errorf("unknown rule %q (use css:<selector>, css:<selector>@<attr>, @<attr>, text or re:<pattern>)", part)
}

func parseCSSStep(expr string) (ruleStep, stepKind, error) {
	sel, attr := expr, ""
	if i := strings.LastIndex(expr, "@"); i >= 0 {
		sel, attr = expr[:i], expr[i+1:]
		if attr == "" {
			return ruleStep{}, stepCSS, fmt.Errorf("empty attribute name in %q", expr)
		}
	}
	if strings.TrimSpace(sel) == "" {
		return ruleStep{}, stepCSS, fmt.Errorf("empty selector")
	}
	s, err := cascadia.Compile(sel)
	if err != nil {
		return ruleStep{}, stepCSS, fmt.Errorf("bad selector %q: %w", sel, err)
	}
	return ruleStep{sel: s, attr: attr}, stepCSS, nil
}

func parseRegexStep(expr string) (ruleStep, stepKind, error) {
	pattern, group := expr, ""
	if i := strings.LastIndex(expr, "@"); i >= 0 {
		pattern, group = expr[:i], expr[i+1:]
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return ruleStep{}, stepRegex, fmt.Errorf("bad pattern %q: %w", pattern, err)
	}
	if group != "" {
		found := false
		for _, name := range re.SubexpNames() {
			if name == group {
				found = true
				break
			}
		}
		if !found {
			return ruleStep{}, stepRegex, fmt.Errorf("pattern %q has no capture group %q", pattern, group)
		}
	}
	return ruleStep{re: re, group: group}, stepRegex, nil
}

// isSelector reports whether the rule is a single css: step that yields
// context nodes for a list rule (bookList, chapterList).
func (r *rule) isSelector() bool {
	return len(r.steps) == 1 && r.steps[0].kind == stepCSS && r.steps[0].attr == ""
}

// selectList evaluates the rule as a list rule: the nodes the css: selector
// matches below ctx, or in the whole document when ctx is nil.
func (r *rule) selectList(doc *document, ctx *html.Node) []*html.Node {
	if !r.isSelector() {
		return nil
	}
	scope := ctx
	if scope == nil {
		scope = doc.root
	}
	return cascadia.QueryAll(scope, r.steps[0].sel)
}

// evalField returns the first non-empty value the rule produces for ctx (or
// for the whole document when ctx is nil).
func (r *rule) evalField(doc *document, ctx *html.Node) string {
	for _, v := range r.evalAll(doc, ctx, 1) {
		if v != "" {
			return v
		}
	}
	return ""
}

// evalList returns every value the rule produces, one per match.
func (r *rule) evalList(doc *document, ctx *html.Node) []string {
	return r.evalAll(doc, ctx, 0)
}

// evalAll runs the pipeline. The subject starts as the context node and
// becomes strings after the first value step.
func (r *rule) evalAll(doc *document, ctx *html.Node, limit int) []string {
	scope := ctx
	if scope == nil {
		scope = doc.root
	}
	var values []string
	add := func(v string) bool { // returns false when the limit is hit
		if v == "" {
			return true
		}
		values = append(values, v)
		return limit <= 0 || len(values) < limit
	}
	var nodes []*html.Node
	for i, st := range r.steps {
		switch st.kind {
		case stepCSS:
			nodes = cascadia.QueryAll(scope, st.sel)
			if st.attr != "" {
				// The matches' attribute values are the subject from here on.
				for _, n := range nodes {
					if !add(doc.attr(n, st.attr)) {
						return values
					}
				}
				nodes = nil
			} else if i == len(r.steps)-1 {
				// The selector is the whole rule: the matches' text.
				for _, n := range nodes {
					if !add(doc.text(n)) {
						return values
					}
				}
				return values
			}
		case stepText:
			for _, n := range nodes {
				if !add(doc.text(n)) {
					return values
				}
			}
			if len(r.steps) == 1 {
				v := doc.text(scope)
				add(v)
			}
			return values
		case stepAttr:
			for _, n := range nodes {
				if !add(doc.attr(n, st.attr)) {
					return values
				}
			}
			if len(r.steps) == 1 {
				add(doc.attr(scope, st.attr))
			}
			return values
		case stepRegex:
			subjects := values
			if len(subjects) == 0 && i == 0 {
				subjects = []string{doc.raw}
			} else if len(subjects) == 0 && len(nodes) > 0 {
				for _, n := range nodes {
					subjects = append(subjects, doc.text(n))
				}
			}
			values = nil
			for _, subject := range subjects {
				m := st.re.FindStringSubmatch(subject)
				if m == nil {
					continue
				}
				v := m[0]
				if len(m) > 1 {
					if st.group != "" {
						if idx := reGroupIndex(st.re, st.group); idx >= 0 {
							v = m[idx]
						}
					} else {
						v = m[1]
					}
				}
				if !add(v) {
					return values
				}
			}
			return values
		}
	}
	return values
}

func reGroupIndex(re *regexp.Regexp, group string) int {
	for i, name := range re.SubexpNames() {
		if name == group {
			return i
		}
	}
	return -1
}
