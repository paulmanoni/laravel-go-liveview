package livelaravel

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// islandAssets are the built files each island loads, read from the
// Vite manifest, for the preload links the engine writes before an
// island. With the dev server running (public/hot) there are none.
type islandAssets struct {
	public string

	mu       sync.Mutex
	modified time.Time
	byName   map[string][]string
}

type manifestChunk struct {
	File    string   `json:"file"`
	CSS     []string `json:"css"`
	Imports []string `json:"imports"`
}

var islandExt = map[string]bool{".vue": true, ".jsx": true, ".tsx": true}

func (a *islandAssets) files(name string) []string {
	if _, err := os.Stat(filepath.Join(a.public, "hot")); err == nil {
		return nil
	}
	build := filepath.Join(a.public, "build")
	p := filepath.Join(build, ".vite", "manifest.json")
	info, err := os.Stat(p)
	if err != nil {
		p = filepath.Join(build, "manifest.json")
		if info, err = os.Stat(p); err != nil {
			return nil
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.byName == nil || !info.ModTime().Equal(a.modified) {
		a.byName = map[string][]string{}
		a.modified = info.ModTime()
		raw, err := os.ReadFile(p)
		var chunks map[string]manifestChunk
		if err == nil && json.Unmarshal(raw, &chunks) == nil {
			for key := range chunks {
				if islandExt[path.Ext(key)] {
					a.byName[islandName(key)] = assetURLs(chunks, key)
				}
			}
		}
	}
	return a.byName[name]
}

// assetURLs are key's file, its imports' and their stylesheets, as
// public URLs.
func assetURLs(chunks map[string]manifestChunk, key string) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(string)
	walk = func(k string) {
		c, ok := chunks[k]
		if !ok || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, "/build/"+c.File)
		for _, css := range c.CSS {
			if !seen[css] {
				seen[css] = true
				out = append(out, "/build/"+css)
			}
		}
		for _, i := range c.Imports {
			walk(i)
		}
	}
	walk(key)
	return out
}

var (
	lowerUpper = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	upperWord  = regexp.MustCompile(`([A-Z])([A-Z][a-z])`)
)

// islandName is the Vite plugin's name for an island file: date_picker.vue
// and DatePicker.vue are DatePicker.
func islandName(file string) string {
	base := strings.TrimSuffix(path.Base(file), path.Ext(file))
	base = lowerUpper.ReplaceAllString(base, "$1-$2")
	base = upperWord.ReplaceAllString(base, "$1-$2")
	base = strings.ToLower(strings.ReplaceAll(base, "_", "-"))
	var sb strings.Builder
	for _, p := range strings.Split(base, "-") {
		if p != "" {
			sb.WriteString(strings.ToUpper(p[:1]) + p[1:])
		}
	}
	return sb.String()
}
