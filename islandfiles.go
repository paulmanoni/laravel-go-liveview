package live

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Island files. A *.jsx, *.tsx, *.vue or *.svelte file among the
// templates is an island: stars.jsx is <island:stars>. Go never runs it;
// it reads the prop names the file declares, where it can, so a tag's
// props, bind: and @events are checked when templates load.
type islandFile struct {
	path  string
	kind  string // react, vue or svelte
	known bool   // the props below were read; else only the name is checked

	props  map[string]bool
	models map[string]bool // props the island writes back (bind:)
	emits  map[string]bool // Vue events
}

var islandKinds = map[string]string{".jsx": "react", ".tsx": "react", ".vue": "vue", ".svelte": "svelte"}

// islandTag is the tag name of an island file: DatePicker.vue and
// date_picker.vue are date-picker.
func islandTag(p string) string {
	base := strings.TrimSuffix(path.Base(p), path.Ext(p))
	return strings.ReplaceAll(kebab(base), "_", "-")
}

var (
	reVueProps   = regexp.MustCompile(`defineProps\s*(<\s*\{([^}]*)\}\s*>\s*\(\s*\)|\(\s*\[([^\]]*)\]\s*\)|\(\s*\{)`)
	reVueModel   = regexp.MustCompile(`defineModel\s*(?:<[^>]*>)?\s*\(\s*(?:["']([\w-]+)["'])?`)
	reVueEmits   = regexp.MustCompile(`defineEmits\s*(?:<([^>]*)>\s*\(\s*\)|\(\s*\[([^\]]*)\]\s*\))`)
	reQuoted     = regexp.MustCompile(`["']([\w:-]+)["']`)
	reTypeKeys   = regexp.MustCompile(`([A-Za-z_$][\w$]*)\??\s*:`)
	reEmitType   = regexp.MustCompile(`\(\s*\w+\s*:\s*["']([\w:-]+)["']`)
	reReactFn    = regexp.MustCompile(`export\s+default\s+function\s*\w*\s*\(\s*\{`)
	reReactName  = regexp.MustCompile(`export\s+default\s+([A-Za-z_$][\w$]*)\s*;?`)
	reSvelte     = regexp.MustCompile(`let\s*\{`)
	reSvelteTail = regexp.MustCompile(`^\s*(?::[^=]*)?=\s*\$props\(\)`)
	reIdent      = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)
)

func readIslandFile(p, src string) *islandFile {
	f := &islandFile{path: p, kind: islandKinds[path.Ext(p)], props: map[string]bool{}, models: map[string]bool{}, emits: map[string]bool{}}
	switch f.kind {
	case "vue":
		f.readVue(src)
	case "react":
		f.readReact(src)
	case "svelte":
		f.readSvelte(src)
	}
	return f
}

func (f *islandFile) readVue(src string) {
	m := reVueProps.FindStringSubmatchIndex(src)
	switch {
	case m == nil:
		f.known = !strings.Contains(src, "props:") // an Options API component: unknown
	case m[4] >= 0: // defineProps<{ a: T; b?: U }>()
		for _, k := range reTypeKeys.FindAllStringSubmatch(src[m[4]:m[5]], -1) {
			f.props[k[1]] = true
		}
		f.known = true
	case m[6] >= 0: // defineProps(["a", "b"])
		for _, k := range reQuoted.FindAllStringSubmatch(src[m[6]:m[7]], -1) {
			f.props[k[1]] = true
		}
		f.known = true
	default: // defineProps({ a: …, b: … })
		keys, ok := objectKeys(src[m[1]:])
		for _, k := range keys {
			f.props[k] = true
		}
		f.known = ok
	}
	for _, mm := range reVueModel.FindAllStringSubmatch(src, -1) {
		name := mm[1]
		if name == "" {
			name = "modelValue"
		}
		f.props[name], f.models[name] = true, true
	}
	if mm := reVueEmits.FindStringSubmatch(src); mm != nil {
		if mm[1] != "" {
			for _, k := range reEmitType.FindAllStringSubmatch(mm[1], -1) {
				f.emits[k[1]] = true
			}
			for _, k := range reTypeKeys.FindAllStringSubmatch(mm[1], -1) {
				f.emits[k[1]] = true
			}
		} else {
			for _, k := range reQuoted.FindAllStringSubmatch(mm[2], -1) {
				f.emits[k[1]] = true
			}
		}
	}
	for e := range f.emits {
		if name, ok := strings.CutPrefix(e, "update:"); ok && f.props[name] {
			f.models[name] = true
		}
	}
}

func (f *islandFile) readReact(src string) {
	start := -1
	if m := reReactFn.FindStringIndex(src); m != nil {
		start = m[1]
	} else if m := reReactName.FindStringSubmatch(src); m != nil {
		// const Stars = ({ … }) => …; export default Stars
		re := regexp.MustCompile(`(?:function\s+` + regexp.QuoteMeta(m[1]) + `\s*\(|(?:const|let|var)\s+` + regexp.QuoteMeta(m[1]) + `\s*=\s*(?:function\s*)?\()\s*\{`)
		if mm := re.FindStringIndex(src); mm != nil {
			start = mm[1]
		}
	}
	if start < 0 {
		return
	}
	keys, ok := patternKeys(src[start:])
	if !ok {
		return
	}
	f.known = true
	for _, k := range keys {
		f.props[k] = true
	}
	for k := range f.props {
		if strings.HasPrefix(k, "on") && strings.HasSuffix(k, "Change") && len(k) > len("onChange") {
			name := k[2 : len(k)-len("Change")]
			name = strings.ToLower(name[:1]) + name[1:]
			if f.props[name] {
				f.models[name] = true
			}
		}
	}
}

func (f *islandFile) readSvelte(src string) {
	for _, m := range reSvelte.FindAllStringIndex(src, -1) {
		keys, end, ok := patternKeysEnd(src[m[1]:])
		if !ok || !reSvelteTail.MatchString(src[m[1]+end:]) {
			continue
		}
		f.known = true
		body := src[m[1] : m[1]+end]
		for _, k := range keys {
			f.props[k] = true
			if regexp.MustCompile(`\b` + regexp.QuoteMeta(k) + `\s*=\s*\$bindable\(`).MatchString(body) {
				f.models[k] = true
			}
		}
		return
	}
}

// patternKeys reads the names of a destructuring pattern whose { is
// just behind src; ok is false for a rest element or nesting.
func patternKeys(src string) ([]string, bool) {
	keys, _, ok := patternKeysEnd(src)
	return keys, ok
}

func patternKeysEnd(src string) (keys []string, end int, ok bool) {
	depth := 0
	var part strings.Builder
	flush := func() bool {
		p := strings.TrimSpace(part.String())
		part.Reset()
		if p == "" {
			return true
		}
		if strings.HasPrefix(p, "...") {
			return false
		}
		// { a = 1 } and { a: renamed }: the prop is a.
		name := p
		if i := strings.IndexAny(name, "=:"); i >= 0 {
			name = name[:i]
		}
		name = strings.TrimSpace(name)
		if !reIdent.MatchString(name) {
			return false
		}
		keys = append(keys, name)
		return true
	}
	for i := 0; i < len(src); i++ {
		switch c := src[i]; c {
		case '{', '(', '[':
			if c == '{' && depth == 0 && !strings.Contains(part.String(), "=") && !strings.Contains(part.String(), ":") {
				return nil, 0, false // a nested pattern
			}
			depth++
			part.WriteByte(c)
		case '}', ')', ']':
			if depth == 0 {
				if c != '}' || !flush() {
					return nil, 0, false
				}
				return keys, i + 1, true
			}
			depth--
			part.WriteByte(c)
		case ',':
			if depth == 0 {
				if !flush() {
					return nil, 0, false
				}
				continue
			}
			part.WriteByte(c)
		default:
			part.WriteByte(c)
		}
	}
	return nil, 0, false
}

// objectKeys reads the top-level keys of an object literal whose { is
// just behind src.
func objectKeys(src string) ([]string, bool) {
	var keys []string
	depth, start := 0, 0
	for i := 0; i < len(src); i++ {
		switch src[i] {
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			if depth == 0 {
				if start <= i {
					if k := strings.TrimSpace(src[start:i]); reIdent.MatchString(k) {
						keys = append(keys, k) // a shorthand last key
					}
				}
				return keys, true
			}
			depth--
		case ':':
			if depth == 0 {
				if k := strings.Trim(strings.TrimSpace(src[start:i]), `"'`); reIdent.MatchString(k) {
					keys = append(keys, k)
				}
				start = len(src) // until the next comma
			}
		case ',':
			if depth == 0 {
				if start < i {
					if k := strings.TrimSpace(src[start:i]); reIdent.MatchString(k) {
						keys = append(keys, k) // { a, b }
					}
				}
				start = i + 1
			}
		}
	}
	return nil, false
}

// checkIsland checks a tag against its island file: name is the tag's
// kebab name; attrs are its attribute names.
func (c *compiler) checkIsland(name string, t *tagToken, ln int) error {
	f := c.islands[name]
	if f == nil {
		names := make([]string, 0, len(c.islands))
		for n := range c.islands {
			names = append(names, n)
		}
		sort.Strings(names)
		// Islands registered in JavaScript have no file: only a near miss
		// of a file's name is an error.
		if hint := didYouMean(name, names); hint != "" {
			best := strings.TrimSuffix(strings.TrimPrefix(hint, " (did you mean "), "?)")
			return fmt.Errorf("%s:%d: <%s>: no island file %s.* (did you mean <island:%s>?)", c.file, ln, t.name, name, best)
		}
		return nil
	}
	if !f.known {
		return nil
	}
	known := make([]string, 0, len(f.props))
	for p := range f.props {
		known = append(known, p)
	}
	sort.Strings(known)
	for _, a := range t.attrs {
		var prop string
		switch {
		case a.name == "load" || a.name == "class" || a.name == "style":
			continue
		case strings.HasPrefix(a.name, ":"):
			prop = a.name[1:]
		case strings.HasPrefix(a.name, "bind:"):
			prop = strings.TrimPrefix(a.name, "bind:")
			if !f.models[prop] {
				return fmt.Errorf("%s:%d: <%s %s>: %s doesn't write %s back; %s", c.file, ln, t.name, a.name, f.path, prop, writeBackHint(f.kind, prop))
			}
			continue
		case isEventAttr(a.name):
			ev := strings.TrimPrefix(strings.TrimPrefix(a.name, "@"), "lv:")
			if f.emits[ev] || f.props["on"+pascal(ev)] || f.props["on"+strings.ToLower(ev)] {
				continue
			}
			return fmt.Errorf("%s:%d: <%s %s>: %s has no %s%s", c.file, ln, t.name, a.name, f.path, eventHint(f.kind, ev), didYouMean("on"+pascal(ev), known))
		default:
			prop = a.name
		}
		if !f.props[prop] {
			return fmt.Errorf("%s:%d: <%s %s>: %s has no prop %s%s", c.file, ln, t.name, a.name, f.path, prop, didYouMean(prop, known))
		}
	}
	return nil
}

func writeBackHint(kind, prop string) string {
	switch kind {
	case "vue":
		return fmt.Sprintf("declare defineModel(%q)", prop)
	case "svelte":
		return fmt.Sprintf("declare %s = $bindable()", prop)
	}
	return fmt.Sprintf("take the props %s and on%sChange", prop, pascal(prop))
}

func eventHint(kind, ev string) string {
	switch kind {
	case "vue":
		return fmt.Sprintf("emit %q (defineEmits) or prop on%s", ev, pascal(ev))
	case "svelte":
		return fmt.Sprintf("prop on%s", strings.ToLower(ev))
	}
	return "prop on" + pascal(ev)
}
