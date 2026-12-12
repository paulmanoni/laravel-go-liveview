package devtool

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// SkipAssets leaves out npm run build before go build.
var SkipAssets bool

// buildAssets runs npm run build when package.json has a build script,
// so the binary embeds the current assets (public/build, with
// //go:embed in public/): the server then needs no Node.
func buildAssets(root string) error {
	if !hasScript(root, "build") {
		return nil
	}
	npm, err := exec.LookPath("npm")
	if err != nil {
		return fmt.Errorf("live: npm isn't installed: it builds the assets the binary embeds (npm run build); install Node, or pass -no-assets to build with public/build as it is")
	}
	fmt.Fprintln(os.Stderr, "live: npm run build")
	c := exec.Command(npm, "run", "build")
	c.Dir, c.Stdout, c.Stderr = root, os.Stderr, os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("live: npm run build: %w", err)
	}
	return nil
}

func hasScript(root, name string) bool {
	b, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return false
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	return json.Unmarshal(b, &pkg) == nil && pkg.Scripts[name] != ""
}
