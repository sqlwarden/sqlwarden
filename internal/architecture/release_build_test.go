package architecture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReleaseBuildsExcludeEngineOnboarding keeps the keyword classifier, which
// decides permissions by guessing, out of every published binary.
func TestReleaseBuildsExcludeEngineOnboarding(t *testing.T) {
	root := repoRoot(t)
	files := []string{".goreleaser.yml", "Dockerfile"}
	workflows, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, workflow := range workflows {
		if name := filepath.Base(workflow); name != "ci.yml" {
			files = append(files, filepath.Join(".github", "workflows", name))
		}
	}
	for _, file := range files {
		content, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(content), "engine_onboarding") {
			t.Errorf("%s uses the engine_onboarding build tag, which is for development only", file)
		}
	}
}
