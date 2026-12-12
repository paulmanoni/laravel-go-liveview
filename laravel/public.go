package livelaravel

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// manifests are where a Vite build writes its manifest, under public/.
var manifests = []string{"build/.vite/manifest.json", "build/manifest.json"}

// publicDir is where the Vite manifest and hot file are read: public/
// when it has a build or a running dev server, else a copy of the
// manifest from Config.Public, the embedded public directory, so a
// binary deployed alone still loads its assets.
type publicDir struct {
	fsys fs.FS

	once sync.Once
	tmp  string
}

func (d *publicDir) dir() string {
	if d == nil || d.fsys == nil || onDisk("public") {
		return "public"
	}
	d.once.Do(func() {
		for _, m := range manifests {
			b, err := fs.ReadFile(d.fsys, m)
			if err != nil {
				continue
			}
			tmp, err := os.MkdirTemp("", "livelaravel-public")
			if err != nil {
				return
			}
			p := filepath.Join(tmp, filepath.FromSlash(m))
			if os.MkdirAll(filepath.Dir(p), 0o755) == nil && os.WriteFile(p, b, 0o644) == nil {
				d.tmp = tmp
			}
			return
		}
	})
	if d.tmp != "" {
		return d.tmp
	}
	return "public"
}

// onDisk reports whether dir has a Vite build or a dev server's hot file.
func onDisk(dir string) bool {
	for _, p := range append([]string{"hot"}, manifests...) {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err == nil {
			return true
		}
	}
	return false
}
