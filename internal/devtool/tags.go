package devtool

import "strings"

// xtag is one component tag of a template, <Card> (or a stale <x-card>),
// as byte offsets into it.
type xtag struct {
	start          int // the '<'
	name           string
	nameAt, nameTo int
	attrs          []xattr
	end            int // after '>', or len(src) if the tag is unclosed
}

type xattr struct {
	name           string
	nameAt, nameTo int
	valAt, valTo   int // inside the quotes; -1 without a value
}

// prop is the prop an attribute sets: :title and title are both title.
func (a xattr) prop() string { return strings.TrimPrefix(a.name, ":") }

// scanTags finds the component tags of a template, skipping {{actions}}.
func scanTags(src string) []xtag { return scanTagsOf(src, false) }

// scanAllTags finds every element tag of a template.
func scanAllTags(src string) []xtag { return scanTagsOf(src, true) }

func scanTagsOf(src string, all bool) []xtag {
	var out []xtag
	for i := 0; i < len(src); i++ {
		if strings.HasPrefix(src[i:], "{{") {
			if k := strings.Index(src[i:], "}}"); k >= 0 {
				i += k + 1
				continue
			}
			return out
		}
		if src[i] != '<' || i+1 >= len(src) {
			continue
		}
		if all && !(src[i+1] >= 'a' && src[i+1] <= 'z' || src[i+1] >= 'A' && src[i+1] <= 'Z') || !all && !strings.HasPrefix(src[i+1:], "x-") && !(src[i+1] >= 'A' && src[i+1] <= 'Z') {
			continue
		}
		t := xtag{start: i, nameAt: i + 1}
		j := i + 1
		for j < len(src) && isNameByte(src[j]) {
			j++
		}
		t.nameTo, t.name = j, src[i+1:j]
		t.end = len(src)
		for j < len(src) {
			c := src[j]
			switch {
			case c == '>':
				t.end = j + 1
				j = len(src)
				continue
			case c == '<':
				// The tag was never closed: stop before the next one.
				t.end = j
				j = len(src)
				continue
			case strings.HasPrefix(src[j:], "{{"):
				k := strings.Index(src[j:], "}}")
				if k < 0 {
					j = len(src)
					continue
				}
				j += k + 2
				continue
			case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/':
				j++
				continue
			}
			a := xattr{nameAt: j, valAt: -1, valTo: -1}
			for j < len(src) && src[j] != '=' && src[j] != '>' && src[j] != '/' && src[j] != '<' && !isSpaceByte(src[j]) {
				j++
			}
			a.nameTo, a.name = j, src[a.nameAt:j]
			if j < len(src) && src[j] == '=' {
				j++
				if j < len(src) && (src[j] == '"' || src[j] == '\'') {
					q := src[j]
					j++
					a.valAt = j
					for j < len(src) && src[j] != q {
						if strings.HasPrefix(src[j:], "{{") {
							if k := strings.Index(src[j:], "}}"); k >= 0 {
								j += k + 2
								continue
							}
						}
						j++
					}
					a.valTo = j
					if j < len(src) {
						j++
					}
				} else {
					a.valAt = j
					for j < len(src) && !isSpaceByte(src[j]) && src[j] != '>' {
						j++
					}
					a.valTo = j
				}
			}
			t.attrs = append(t.attrs, a)
		}
		out = append(out, t)
		if t.end > i {
			i = t.end - 1
		}
	}
	return out
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == ':' || c == '_'
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// component is the tag's component: Data (or x-data) is data; x-slot:…
// and <DIV> are none.
func (t xtag) component() string {
	if t.name != "" && t.name[0] >= 'A' && t.name[0] <= 'Z' {
		if !isComponentName(t.name) {
			return ""
		}
		return kebab(t.name)
	}
	n := strings.TrimPrefix(t.name, "x-")
	if strings.HasPrefix(n, "slot") && (len(n) == 4 || n[4] == ':') {
		return ""
	}
	return n
}

// didYouMean is the closest known name, if one is close.
func didYouMean(name string, known []string) string {
	best, bestD := "", len(name)/2+2
	for _, k := range known {
		if d := levenshtein(name, k); d < bestD {
			best, bestD = k, d
		}
	}
	return best
}

func levenshtein(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
