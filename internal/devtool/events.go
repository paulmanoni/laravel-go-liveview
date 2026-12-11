package devtool

import (
	"fmt"
	"sort"
	"strings"
)

var domEvents = []string{"click", "dblclick", "submit", "change", "input", "keydown", "keyup", "focus", "blur", "mouseenter", "mouseleave"}

var eventMods = []string{"prevent", "stop", "self", "once", "debounce.300ms", "throttle.300ms", "enter", "escape", "space", "tab", "up", "down", "left", "right", "delete", "backspace"}

var jsCommands = []struct{ name, snippet, doc string }{
	{"js.show", "js.show('$1')", "Show the elements matching a selector."},
	{"js.hide", "js.hide('$1')", "Hide the elements matching a selector."},
	{"js.toggle", "js.toggle('$1')", "Toggle the elements matching a selector."},
	{"js.focus", "js.focus('$1')", "Focus the element matching a selector."},
	{"js.addClass", "js.addClass('$1', '$2')", "Add a class to the elements matching a selector."},
	{"js.removeClass", "js.removeClass('$1', '$2')", "Remove a class from the elements matching a selector."},
	{"js.dispatch", "js.dispatch('$1', '$2')", "Dispatch a DOM event on the elements matching a selector."},
	{"js.navigate", "js.navigate('$1')", "Go to a URL."},
}

func isEventAttr(name string) bool {
	return strings.HasPrefix(name, "@") || strings.HasPrefix(name, "lv:")
}

// ownerOf is the struct whose methods the template at uri calls.
func (s *lsp) ownerOf(uri string) *typeInfo {
	comps := s.components()
	return owner(uriPath(uri), comps, s.types)
}

// eventCompletion completes @event names and modifiers in a tag, and
// handler names inside an @event value.
func (s *lsp) eventCompletion(uri, text string, off int, pos position) ([]map[string]any, bool) {
	items := []map[string]any{}
	for _, t := range scanAllTags(text) {
		if off <= t.nameTo || off > t.end || off == t.end && t.end != len(text) && text[t.end-1] == '>' {
			continue
		}
		// Inside an attribute value?
		for _, a := range t.attrs {
			if a.valAt >= 0 && off >= a.valAt && off <= a.valTo {
				if !isEventAttr(a.name) {
					return nil, false
				}
				return s.handlerItems(uri, text, a, off), true
			}
		}
		// An attribute name being typed.
		i := off
		for i > t.nameTo && !isSpaceByte(text[i-1]) && text[i-1] != '"' && text[i-1] != '\'' {
			i--
		}
		partial := text[i:off]
		if len(partial) >= 2 && strings.HasPrefix("lv-navigate", partial) {
			r := rng{offsetPos(text, i), pos}
			return []map[string]any{{
				"label": "lv-navigate", "kind": 10, "detail": "navigate without a page load",
				"documentation": "Links and GET forms inside move without a page load: a patch to the same path (HandleParams runs), else the other live page swapped in. \"replace\" replaces the history entry; \"off\" opts out.",
				"textEdit":      map[string]any{"range": r, "newText": "lv-navigate"},
			}}, true
		}
		if !strings.HasPrefix(partial, "@") {
			return nil, false
		}
		r := rng{offsetPos(text, i), pos}
		if dot := strings.IndexByte(partial, '.'); dot >= 0 {
			base := partial[:strings.LastIndexByte(partial, '.')+1]
			for _, m := range eventMods {
				items = append(items, map[string]any{
					"label": m, "kind": 14, "detail": "modifier",
					"textEdit": map[string]any{"range": r, "newText": base + m},
				})
			}
			return items, true
		}
		for _, e := range domEvents {
			items = append(items, map[string]any{
				"label": "@" + e, "kind": 23, "detail": "DOM event",
				"textEdit": map[string]any{"range": r, "newText": "@" + e + `="$1"`}, "insertTextFormat": 2,
				"command": map[string]any{"title": "Suggest", "command": "editor.action.triggerSuggest"},
			})
		}
		return items, true
	}
	return nil, false
}

// handlerItems are the owner's handlers and the js commands.
func (s *lsp) handlerItems(uri, text string, a xattr, off int) []map[string]any {
	items := []map[string]any{}
	i := off
	for i > a.valAt && (isIdentByte(text[i-1]) || text[i-1] == '.') {
		i--
	}
	r := rng{offsetPos(text, i), offsetPos(text, off)}
	if t := s.ownerOf(uri); t != nil {
		for _, m := range t.handlers(true) {
			insert := m.Name
			if len(m.Params) > 0 {
				insert += "($1)"
			}
			item := map[string]any{
				"label": m.Name, "kind": 2, "detail": m.Signature, "documentation": m.Doc,
				"textEdit": map[string]any{"range": r, "newText": insert}, "insertTextFormat": 2,
				"labelDetails": map[string]any{"description": "ctx ✓"},
			}
			if !m.Handler {
				item["labelDetails"] = map[string]any{"description": needs(m)}
				item["sortText"] = "y" + m.Name
				item["tags"] = []int{1} // shown struck through
			}
			items = append(items, item)
		}
	}
	for _, c := range jsCommands {
		items = append(items, map[string]any{
			"label": c.name, "kind": 3, "detail": "client command, no round trip", "documentation": c.doc,
			"textEdit": map[string]any{"range": r, "newText": c.snippet}, "insertTextFormat": 2, "sortText": "z" + c.name,
		})
	}
	return items
}

func isIdentByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// calls are the handler names an event value calls, with their offsets.
func calls(text string, a xattr) [][2]int {
	var out [][2]int
	v := text[a.valAt:a.valTo]
	start := 0
	depth := 0
	var quote byte
	for i := 0; i <= len(v); i++ {
		if i < len(v) {
			c := v[i]
			switch {
			case quote != 0:
				if c == quote {
					quote = 0
				}
				continue
			case c == '\'' || c == '"':
				quote = c
				continue
			case c == '(':
				depth++
				continue
			case c == ')':
				depth--
				continue
			case c != ';' || depth > 0:
				continue
			}
		}
		stmt := v[start:i]
		lead := len(stmt) - len(strings.TrimLeft(stmt, " \t\n"))
		j := lead
		for j < len(stmt) && isIdentByte(stmt[j]) {
			j++
		}
		name := stmt[lead:j]
		if name != "" && name != "js" && !strings.HasPrefix(stmt[lead:], "js.") {
			out = append(out, [2]int{a.valAt + start + lead, a.valAt + start + j})
		}
		start = i + 1
	}
	return out
}

// handlerAt is the handler named under the cursor, in an @event value.
func (s *lsp) handlerAt(p docPos) (*methodInfo, int, int) {
	text := s.docs[p.TextDocument.URI]
	off := posOffset(text, p.Position)
	t := s.ownerOf(p.TextDocument.URI)
	if t == nil {
		return nil, 0, 0
	}
	for _, tag := range scanAllTags(text) {
		for _, a := range tag.attrs {
			if !isEventAttr(a.name) || a.valAt < 0 || off < a.valAt || off > a.valTo {
				continue
			}
			for _, c := range calls(text, a) {
				if off >= c[0] && off <= c[1] {
					if m := t.Methods[text[c[0]:c[1]]]; m != nil {
						return m, c[0], c[1]
					}
				}
			}
		}
	}
	return nil, 0, 0
}

// diagnoseEvents reports handlers the owner doesn't have.
func (s *lsp) diagnoseEvents(uri, text string) []diag {
	t := s.ownerOf(uri)
	if t == nil {
		return nil
	}
	var names []string
	for _, m := range t.handlers() {
		names = append(names, m.Name)
	}
	sort.Strings(names)
	var out []diag
	for _, tag := range scanAllTags(text) {
		for _, a := range tag.attrs {
			if !isEventAttr(a.name) || a.valAt < 0 {
				continue
			}
			for _, c := range calls(text, a) {
				name := text[c[0]:c[1]]
				m := t.Methods[name]
				switch {
				case m == nil || reserved[name]:
					msg := fmt.Sprintf("%s has no handler %s", t.Name, name)
					if dm := didYouMean(name, names); dm != "" {
						msg += fmt.Sprintf(" (did you mean %s?)", dm)
					}
					out = append(out, diag{c[0], c[1], msg})
				case !m.Handler:
					out = append(out, diag{c[0], c[1], fmt.Sprintf("%s.%s %s: a handler is func(ctx context.Context, …) error", t.Name, name, needs(m))})
				}
			}
		}
	}
	return out
}

// needs says what keeps a method from being a handler.
func needs(m *methodInfo) string {
	if !m.HasCtx {
		return "needs ctx context.Context first"
	}
	return "must return nothing or an error"
}

// inlayHints show, in the template, the context each handler call
// passes for you: Add(1) reads as Add(ctx, 1).
func (s *lsp) inlayHints(uri string) []map[string]any {
	text := s.docs[uri]
	t := s.ownerOf(uri)
	out := []map[string]any{}
	if t == nil {
		return out
	}
	for _, tag := range scanAllTags(text) {
		for _, a := range tag.attrs {
			if !isEventAttr(a.name) || a.valAt < 0 {
				continue
			}
			for _, c := range calls(text, a) {
				m := t.Methods[text[c[0]:c[1]]]
				if m == nil || !m.HasCtx {
					continue
				}
				at, label := c[1], "(ctx)"
				if len(m.Params) > 0 {
					label = "(ctx, …)"
				}
				if c[1] < len(text) && text[c[1]] == '(' {
					at, label = c[1]+1, "ctx"
					if close := c[1] + 1; close < len(text) && text[close] != ')' {
						label = "ctx, "
					}
				}
				out = append(out, map[string]any{
					"position": offsetPos(text, at), "label": label, "kind": 2,
					"tooltip": "ctx context.Context is passed for you",
				})
			}
		}
	}
	return out
}

// signatureHelp shows the handler's parameters while typing its
// arguments, ctx marked as passed for you.
func (s *lsp) signatureHelp(p docPos) any {
	text := s.docs[p.TextDocument.URI]
	off := posOffset(text, p.Position)
	t := s.ownerOf(p.TextDocument.URI)
	if t == nil {
		return nil
	}
	for _, tag := range scanAllTags(text) {
		for _, a := range tag.attrs {
			if !isEventAttr(a.name) || a.valAt < 0 || off < a.valAt || off > a.valTo {
				continue
			}
			for _, c := range calls(text, a) {
				if c[1] >= len(text) || text[c[1]] != '(' || off <= c[1] {
					continue
				}
				// The cursor must be inside this call's parentheses.
				depth, arg, inside := 0, 0, false
				for i := c[1]; i < off && i < a.valTo; i++ {
					switch text[i] {
					case '(':
						depth++
					case ')':
						depth--
					case ',':
						if depth == 1 {
							arg++
						}
					}
					inside = depth > 0
				}
				m := t.Methods[text[c[0]:c[1]]]
				if !inside || m == nil {
					continue
				}
				params := []map[string]any{}
				label := m.Name + "("
				if m.HasCtx {
					params = append(params, map[string]any{"label": "ctx", "documentation": "context.Context, passed for you"})
					label += "ctx"
					if len(m.Params) > 0 {
						label += ", "
					}
				}
				for i, prm := range m.Params {
					if i > 0 {
						label += ", "
					}
					params = append(params, map[string]any{"label": prm})
					label += prm
				}
				label += ")"
				active := arg
				if m.HasCtx {
					active++
				}
				doc := "ctx is passed for you: write only the arguments after it."
				if m.Doc != "" {
					doc = m.Doc + "\n\n" + doc
				}
				return map[string]any{
					"signatures":      []map[string]any{{"label": label, "documentation": doc, "parameters": params}},
					"activeSignature": 0, "activeParameter": active,
				}
			}
		}
	}
	return nil
}
