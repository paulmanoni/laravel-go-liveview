package live

import (
	"fmt"
	"regexp"
	"strings"
)

// <Suspense> shows a fallback until the browser joins, then its content:
// the components inside render, and run their Init, only then.
//
//	<Suspense>
//	  <OrdersTable />
//	  <x-slot:fallback><div class="skeleton"></div></x-slot:fallback>
//	</Suspense>
//
// It is built in, so no import, and compiles to
// {{if lvReady $}}content{{else}}fallback{{end}}.

var suspenseTag = regexp.MustCompile(`<(/?)Suspense\b([^>]*)>`)

const (
	fallbackOpen  = "<x-slot:fallback>"
	fallbackClose = "</x-slot:fallback>"
)

// expandSuspense rewrites the <Suspense> elements of a template.
func expandSuspense(file, src string) (string, error) {
	if !strings.Contains(src, "Suspense") {
		return src, nil
	}
	var out strings.Builder
	rest, at := src, 0
	for {
		m := suspenseTag.FindStringSubmatchIndex(rest)
		if m == nil {
			out.WriteString(rest)
			return out.String(), nil
		}
		ln := line(src, at+m[0])
		if rest[m[2]:m[3]] == "/" {
			return "", fmt.Errorf("%s:%d: </Suspense> closes no <Suspense>", file, ln)
		}
		if attrs := strings.TrimSpace(rest[m[4]:m[5]]); attrs != "" {
			if strings.HasSuffix(attrs, "/") {
				return "", fmt.Errorf("%s:%d: <Suspense /> has nothing to wait for: put the content inside <Suspense>…</Suspense>", file, ln)
			}
			return "", fmt.Errorf("%s:%d: <Suspense> takes no attributes (%s); the fallback is <x-slot:fallback>", file, ln, attrs)
		}
		// The matching close, past nested ones.
		depth, end, closeEnd := 1, -1, -1
		for _, n := range suspenseTag.FindAllStringSubmatchIndex(rest[m[1]:], -1) {
			if rest[m[1]+n[2]:m[1]+n[3]] == "/" {
				depth--
			} else {
				depth++
			}
			if depth == 0 {
				end, closeEnd = m[1]+n[0], m[1]+n[1]
				break
			}
		}
		if end < 0 {
			return "", fmt.Errorf("%s:%d: <Suspense> is never closed", file, ln)
		}
		inner := rest[m[1]:end]
		content, fallback := inner, ""
		trimmed := strings.TrimSpace(inner)
		switch {
		case strings.HasPrefix(trimmed, fallbackOpen):
			i := strings.Index(inner, fallbackOpen)
			j := strings.Index(inner, fallbackClose)
			if j < 0 {
				return "", fmt.Errorf("%s:%d: <x-slot:fallback> is never closed", file, ln)
			}
			fallback, content = inner[i+len(fallbackOpen):j], inner[:i]+inner[j+len(fallbackClose):]
		case strings.HasSuffix(trimmed, fallbackClose):
			i := strings.LastIndex(inner, fallbackOpen)
			j := strings.LastIndex(inner, fallbackClose)
			if i < 0 {
				return "", fmt.Errorf("%s:%d: </x-slot:fallback> closes no <x-slot:fallback>", file, ln)
			}
			fallback, content = inner[i+len(fallbackOpen):j], inner[:i]+inner[j+len(fallbackClose):]
		}
		content, err := expandSuspense(file, content)
		if err != nil {
			return "", err
		}
		if fallback, err = expandSuspense(file, fallback); err != nil {
			return "", err
		}
		out.WriteString(rest[:m[0]])
		out.WriteString("{{if lvReady $}}" + content + "{{else}}" + fallback + "{{end}}")
		at += closeEnd
		rest = rest[closeEnd:]
	}
}
