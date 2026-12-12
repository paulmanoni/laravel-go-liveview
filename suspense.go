package live

import (
	"bytes"
	"fmt"
	"log"
	"reflect"
	"regexp"
	"strings"
)

// Suspense is built in, so a template uses it without an import:
//
//	<Suspense>
//	  <OrdersTable />
//	  <slot:fallback><div class="skeleton"></div></slot:fallback>
//	  <slot:error><p>Couldn't load the orders.</p></slot:error>
//	</Suspense>
//
// The first paint shows the fallback. Once the browser joins, the page
// renders again with the content, so the components inside run their
// Init only then. If the content fails, the error slot shows instead.
type suspense struct {
	Component
	Children Node
	Fallback Node
	Error    Node
}

var (
	suspenseT  = reflect.TypeFor[suspense]()
	suspenseCT = func() *componentType {
		ct, err := describe(suspenseT)
		if err != nil {
			panic(err)
		}
		return ct
	}()
)

// suspenseTags spell the built-in's tags and slots as the compiler
// reads them: <Suspense> is <x-suspense>, <slot:name> is <x-slot:name>.
var suspenseTags = regexp.MustCompile(`<(/?)(Suspense\b|slot:)`)

func expandSuspense(src string) string {
	return suspenseTags.ReplaceAllStringFunc(src, func(m string) string {
		sm := suspenseTags.FindStringSubmatch(m)
		if sm[2] == "slot:" {
			return "<" + sm[1] + "x-slot:"
		}
		return "<" + sm[1] + "x-suspense"
	})
}

// fallbackDelay is how long a fallback stays invisible: content that
// arrives sooner replaces it without a flash.
const fallbackDelay = "200ms"

// fallbackOpen wraps a fallback, which shows after fallbackDelay. Its
// boxes keep their space while hidden, so nothing moves when it shows.
const fallbackOpen = `<lv-fallback><style>lv-fallback{display:contents}lv-fallback>*{animation:lv-fallback 0s ` + fallbackDelay +
	` backwards}@keyframes lv-fallback{from,to{visibility:hidden}}</style>`

// suspend renders a <Suspense>: its fallback until a browser joins,
// then its content, or its error slot when the content fails.
func (s *templateSet) suspend(f *frame, root, dot any, kv []any) (any, error) {
	r := f.r
	slots := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		if k, ok := kv[i].(string); ok && strings.HasPrefix(k, "$slot:") {
			slots[strings.TrimPrefix(k, "$slot:")] = kv[i+1].(string)
		}
	}
	run := func(name string) (Node, error) {
		if name == "" {
			return "", nil
		}
		var buf bytes.Buffer
		r.dots = append(r.dots, dot)
		r.slotLive = append(r.slotLive, len(r.slotLive) > 0 && r.slotLive[len(r.slotLive)-1])
		err := executeTo(s.t, &buf, name, root)
		r.dots = r.dots[:len(r.dots)-1]
		r.slotLive = r.slotLive[:len(r.slotLive)-1]
		return Node(buf.String()), err
	}
	sp := &suspense{}
	var err error
	if r.s != nil && !r.s.joined {
		r.s.suspended.Store(true)
		sp.Children, err = run(slots["fallback"])
		if sp.Children != "" {
			sp.Children = fallbackOpen + sp.Children + "</lv-fallback>"
		}
	} else if sp.Children, err = run(slots[""]); err != nil && slots["error"] != "" {
		log.Print(fmt.Errorf("live: <Suspense>: %w", err))
		sp.Children, err = run(slots["error"])
	}
	if err != nil {
		return nil, err
	}
	r.enter(sp, f.path, f.cid)
	return sp, nil
}
