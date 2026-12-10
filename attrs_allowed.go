package live

import (
	"strings"
	"unicode"
)

// pascal turns a tag or slot name into a Go identifier: date-picker → DatePicker.
func pascal(s string) string {
	var b strings.Builder
	up := true
	for _, r := range s {
		if r == '-' || r == '_' || r == '.' {
			up = true
			continue
		}
		if up {
			r = unicode.ToUpper(r)
			up = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

var globalAttrs = set("id", "class", "style", "title", "role", "tabindex", "hidden",
	"lang", "dir", "slot", "draggable", "inert", "autofocus", "accesskey",
	"contenteditable", "spellcheck", "translate", "popover", "enterkeyhint", "inputmode")

var tagAttrs = map[string]map[string]bool{
	"button":   set("type", "disabled", "name", "value", "form", "formaction", "formmethod", "popovertarget"),
	"a":        set("href", "target", "rel", "download", "hreflang", "type", "referrerpolicy"),
	"input":    set("type", "name", "value", "placeholder", "disabled", "readonly", "required", "checked", "min", "max", "step", "minlength", "maxlength", "pattern", "autocomplete", "multiple", "accept", "list", "size", "form"),
	"select":   set("name", "disabled", "required", "multiple", "size", "autocomplete", "form"),
	"textarea": set("name", "placeholder", "disabled", "readonly", "required", "rows", "cols", "minlength", "maxlength", "wrap", "autocomplete", "form"),
	"img":      set("src", "alt", "width", "height", "loading", "decoding", "srcset", "sizes", "referrerpolicy"),
	"form":     set("action", "method", "enctype", "target", "novalidate", "autocomplete", "name"),
	"label":    set("for", "form"),
	"td":       set("colspan", "rowspan", "headers"),
	"th":       set("colspan", "rowspan", "headers", "scope", "abbr"),
	"li":       set("value"),
	"ol":       set("start", "reversed", "type"),
	"dialog":   set("open"),
	"details":  set("open", "name"),
	"iframe":   set("src", "srcdoc", "name", "width", "height", "allow", "loading", "sandbox", "referrerpolicy"),
	"video":    set("src", "poster", "controls", "autoplay", "loop", "muted", "playsinline", "preload", "width", "height"),
	"audio":    set("src", "controls", "autoplay", "loop", "muted", "preload"),
}

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// extraAllowed reports whether key may fall through to a component whose
// root element is rootTag without the component declaring live.Attrs.
func extraAllowed(key, rootTag string) bool {
	if globalAttrs[key] {
		return true
	}
	for _, p := range []string{"aria-", "data-", "lv-"} {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return tagAttrs[rootTag][key]
}

func hasAttrNamed(t *tagToken, name string) bool {
	for _, a := range t.attrs {
		if a.name == name {
			return true
		}
	}
	return false
}
