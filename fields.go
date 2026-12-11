package live

import (
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"text/template/parse"
)

// Field checks. A page's and a component's types are known when their
// templates load, so a field path read from the template's own dot or
// from $ is checked against them: {{.Titel}} is a typo at startup, not
// a 500 when the line renders. Paths through maps, interfaces and
// anything a method returns past its first result stay unchecked.

// checkFields reports the first field path of tree that typ (the
// template's dot and $) doesn't have.
func checkFields(tree *parse.Tree, typ reflect.Type) error {
	var err error
	walk(tree.Root, true, func(n parse.Node, top bool) {
		if err != nil {
			return
		}
		var path []string
		switch n := n.(type) {
		case *parse.FieldNode:
			if !top {
				return
			}
			path = n.Ident
		case *parse.VariableNode:
			if n.Ident[0] != "$" && n.Ident[0] != partialVar {
				return
			}
			path = n.Ident[1:]
		default:
			return
		}
		if msg := missingField(typ, path); msg != "" {
			loc, _ := tree.ErrorContext(n)
			err = fmt.Errorf("live: %s: %s", loc, msg)
		}
	})
	return err
}

// missingField is why typ has no path, or "".
func missingField(typ reflect.Type, path []string) string {
	t := typ
	for _, name := range path {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return "" // a map, an interface…: known when it renders
		}
		if m, ok := reflect.PointerTo(t).MethodByName(name); ok {
			if m.Type.NumOut() == 0 {
				return ""
			}
			t = m.Type.Out(0)
			continue
		}
		f, ok := t.FieldByName(name)
		if !ok || !f.IsExported() {
			var names []string
			for i := 0; i < t.NumField(); i++ {
				if sf := t.Field(i); sf.IsExported() {
					names = append(names, sf.Name)
				}
			}
			pt := reflect.PointerTo(t)
			for i := 0; i < pt.NumMethod(); i++ {
				names = append(names, pt.Method(i).Name)
			}
			sort.Strings(names)
			return fmt.Sprintf("%s has no field or method %s%s", t.Name(), name, didYouMean(name, names))
		}
		t = f.Type
	}
	return ""
}

// fieldProblem is a field check's error with Config.Dev, which stops
// the app at startup; without it, a warning, since the line may never
// render.
func fieldProblem(err error, dev bool) error {
	if err == nil || dev {
		return err
	}
	slog.Warn(err.Error())
	return nil
}
