package devtool

import (
	"strings"
)

// helperMembers are the members of what a helper returns, for completion
// and hover after "request.": the framework's *web.Request, with the
// *http.Request it embeds.
var helperMembers = map[string][]struct{ name, detail, doc string }{
	"request": {
		{"RouteIs", "RouteIs(patterns ...string) bool", "Whether the current route's name matches one of the patterns; `*` is a wildcard: `request.RouteIs \"orders.*\"`."},
		{"Is", "Is(patterns ...string) bool", "Whether the path (without the leading /) matches one of the patterns; `*` is a wildcard: `request.Is \"admin/*\"`."},
		{"Route", "Route() web.Route", "The matched route: `.Name`, `.Pattern`."},
		{"RouteField", "RouteField(param string) string", "A route parameter's value: `request.RouteField \"order\"`."},
		{"URL", "URL *url.URL", "The request URL: `request.URL.Path`, `request.URL.RawQuery`."},
		{"Method", "Method string", "The HTTP method: GET, POST…"},
		{"Host", "Host string", "The Host header."},
		{"Header", "Header http.Header", "The request headers: `request.Header.Get \"Accept\"`."},
		{"FormValue", "FormValue(key string) string", "A query or form value: `request.FormValue \"q\"`."},
		{"Referer", "Referer() string", "The Referer header."},
		{"UserAgent", "UserAgent() string", "The User-Agent header."},
		{"FullURL", "FullURL() string", "The absolute URL with its query."},
		{"FullURLWithoutQuery", "FullURLWithoutQuery(keys ...string) string", "The absolute URL without the named query keys."},
		{"Root", "Root() string", "The scheme and host: https://example.com."},
		{"Hostname", "Hostname() string", "The host without its port."},
		{"IP", "IP() string", "The client's IP address."},
		{"IsSecure", "IsSecure() bool", "Whether the request came over HTTPS."},
		{"IsJSON", "IsJSON() bool", "Whether the body is JSON."},
		{"IsAJAX", "IsAJAX() bool", "Whether it is an XMLHttpRequest."},
		{"IsPrefetch", "IsPrefetch() bool", "Whether the browser is prefetching."},
		{"ExpectsJSON", "ExpectsJSON() bool", "Whether the client expects a JSON answer."},
		{"WantsJSON", "WantsJSON() bool", "Whether JSON is the client's preferred type."},
		{"Accepts", "Accepts(contentTypes ...string) bool", "Whether the client accepts one of the types."},
		{"Prefers", "Prefers(contentTypes ...string) string", "The type the client prefers, of those given."},
		{"BearerToken", "BearerToken() string", "The Authorization header's bearer token."},
		{"CookieValue", "CookieValue(name string) string", "A cookie's value, or \"\"."},
		{"HasSession", "HasSession() bool", "Whether the request has a session."},
		{"HasValidSignature", "HasValidSignature() bool", "Whether a signed URL's signature is valid."},
		{"ID", "ID() string", "The request's id, as logged."},
	},
}

// helperFuncs are the functions a file can call: Go's and the engine's,
// and the framework's in an app that uses livelaravel.
func (s *lsp) helperFuncs() []struct{ name, detail, doc string } {
	funcs := templateFuncs
	if s.usesLaravel() {
		funcs = append(funcs[:len(funcs):len(funcs)], laravelFuncs...)
	}
	return funcs
}

// actionAround is the {{…}} holding off.
func actionAround(text string, off int) (action, bool) {
	for _, a := range actions(text, nil, nil) {
		if off >= a.at && off <= a.to {
			return a, true
		}
	}
	return action{}, false
}

// helperMemberCompletion completes the members of a helper's result:
// request.RouteIs and the rest.
func (s *lsp) helperMemberCompletion(text string, off int) ([]map[string]any, bool) {
	a, ok := actionAround(text, off)
	if !ok {
		return nil, false
	}
	i := off
	for i > a.at && isIdentByte(text[i-1]) {
		i--
	}
	if i == a.at || text[i-1] != '.' {
		return nil, false
	}
	j := i - 1
	for j > a.at && isIdentByte(text[j-1]) {
		j--
	}
	if j > a.at && (text[j-1] == '.' || text[j-1] == '$') {
		return nil, false // a field chain, not a helper
	}
	members, ok := helperMembers[text[j:i-1]]
	if !ok || !s.isHelper(text[j:i-1]) {
		return nil, false
	}
	r := rng{offsetPos(text, i), offsetPos(text, off)}
	items := []map[string]any{}
	for _, m := range members {
		items = append(items, map[string]any{"label": m.name, "kind": 2, "detail": m.detail, "documentation": m.doc,
			"textEdit": map[string]any{"range": r, "newText": m.name}})
	}
	return items, true
}

func (s *lsp) isHelper(name string) bool {
	for _, f := range s.helperFuncs() {
		if f.name == name {
			return true
		}
	}
	return false
}

// helperHover describes the function, or the helper member, under off.
func (s *lsp) helperHover(text string, off int) (string, int, int, bool) {
	if _, ok := actionAround(text, off); !ok {
		return "", 0, 0, false
	}
	at, to := off, off
	for at > 0 && isIdentByte(text[at-1]) {
		at--
	}
	for to < len(text) && isIdentByte(text[to]) {
		to++
	}
	if at == to {
		return "", 0, 0, false
	}
	word := text[at:to]
	if at > 0 && text[at-1] == '.' {
		// A member: helper.Member.
		j := at - 1
		for j > 0 && isIdentByte(text[j-1]) {
			j--
		}
		if j > 0 && (text[j-1] == '.' || text[j-1] == '$') {
			return "", 0, 0, false
		}
		owner := text[j : at-1]
		if !s.isHelper(owner) {
			return "", 0, 0, false
		}
		for _, m := range helperMembers[owner] {
			if m.name == word {
				return "```go\n" + owner + "." + m.detail + "\n```\n\n" + m.doc, at, to, true
			}
		}
		return "", 0, 0, false
	}
	if at > 0 && text[at-1] == '$' {
		return "", 0, 0, false
	}
	for _, f := range s.helperFuncs() {
		if f.name == word {
			v := "```\n" + f.detail + "\n```\n\n" + f.doc
			if _, ok := helperMembers[word]; ok {
				var names []string
				for _, m := range helperMembers[word] {
					names = append(names, m.name)
				}
				v += "\n\nMembers: " + strings.Join(names, ", ") + "."
			}
			return v, at, to, true
		}
	}
	return "", 0, 0, false
}
