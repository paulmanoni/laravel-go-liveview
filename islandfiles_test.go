package live

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

func keysOf(m map[string]bool) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestReadIslandFile(t *testing.T) {
	cases := []struct {
		path, src     string
		known         bool
		props, models []string
	}{
		{"stars.jsx", `export default function Stars({ max = 5, stars, onStarsChange, onSubmit }) { return null }`,
			true, []string{"max", "onStarsChange", "onSubmit", "stars"}, []string{"stars"}},
		{"Chart.tsx", "type P = { data: number[] }\nconst Chart = ({ data, title: heading }: P) => null;\nexport default Chart;",
			true, []string{"data", "title"}, []string{}},
		{"any.jsx", `export default function Any(props) { return null }`, false, []string{}, []string{}},
		{"rest.jsx", `export default function R({ a, ...rest }) {}`, false, []string{}, []string{}},
		{"week.vue", `<script setup>
const props = defineProps(["days", "onBook"]);
const picked = defineModel("picked");
const emit = defineEmits(["book"]);
</script>`, true, []string{"days", "onBook", "picked"}, []string{"picked"}},
		{"typed.vue", `<script setup lang="ts">
defineProps<{ days: string[]; size?: number }>()
const v = defineModel<string>()
defineEmits<{ (e: 'update:size', n: number): void }>()
</script>`, true, []string{"days", "modelValue", "size"}, []string{"modelValue", "size"}},
		{"obj.vue", `<script setup>defineProps({ days: { type: Array, default: () => [] }, size: Number })</script>`,
			true, []string{"days", "size"}, []string{}},
		{"options.vue", `<script>export default { props: ["a"] }</script>`, false, []string{}, []string{}},
		{"rate.svelte", `<script>let { max = 5, stars = $bindable(0), onsubmit } = $props();</script>`,
			true, []string{"max", "onsubmit", "stars"}, []string{"stars"}},
	}
	for _, c := range cases {
		f := readIslandFile(c.path, c.src)
		if f.known != c.known {
			t.Errorf("%s: known %v", c.path, f.known)
			continue
		}
		if !c.known {
			continue
		}
		if got := keysOf(f.props); !reflect.DeepEqual(got, c.props) {
			t.Errorf("%s: props %v, want %v", c.path, got, c.props)
		}
		if got := keysOf(f.models); !reflect.DeepEqual(got, c.models) {
			t.Errorf("%s: models %v, want %v", c.path, got, c.models)
		}
	}
	if got := islandTag("components/DatePicker.vue"); got != "date-picker" {
		t.Errorf("tag %s", got)
	}
}

// An island file checks its tags when templates load.
func TestIslandFileChecks(t *testing.T) {
	stars := `export default function Stars({ max, stars, onStarsChange, onSubmit }) { return null }`
	ok := `<island:stars :max="5" bind:stars="Picked" @submit="Book" load="idle" class="x" />`
	files := map[string]string{"planner.html": ok, "stars.jsx": stars}
	e, err := engineWith(t, files)
	if err != nil {
		t.Fatal(err)
	}
	e.Page(Proto(&planner{}))
	for src, want := range map[string]string{
		`<island:starz />`:                   `no island file starz.* (did you mean <island:stars>?)`,
		`<island:stars :mx="5" />`:           `stars.jsx has no prop mx (did you mean max?)`,
		`<island:stars bind:max="Picked" />`: `doesn't write max back; take the props max and onMaxChange`,
		`<island:stars @submitt="Book" />`:   `stars.jsx has no prop onSubmitt (did you mean onSubmit?)`,
		`<island:other-thing size="lg" />`:   ``, // registered in JavaScript: not checked
	} {
		_, err := engineWith(t, map[string]string{"planner.html": src, "stars.jsx": stars})
		if want == "" {
			if err != nil {
				t.Errorf("%s: %v", src, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", src, err, want)
		}
	}
	if _, err := engineWith(t, map[string]string{"planner.html": ok, "stars.jsx": stars, "x/Stars.vue": `<script setup></script>`}); err == nil || !strings.Contains(err.Error(), "are both <island:stars>") {
		t.Errorf("duplicate: %v", err)
	}
}
