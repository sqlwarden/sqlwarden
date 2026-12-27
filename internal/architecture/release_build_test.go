package architecture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseIncludesMCPLicenses(t *testing.T) {
	const license = "internal/mcp/LICENSE.dependencies"
	root := repoRoot(t)
	archive, err := os.ReadFile(filepath.Join(root, ".goreleaser.yml"))
	if err != nil {
		t.Fatal(err)
	}
	_, files, _ := strings.Cut(string(archive), "    files:\n")
	if !strings.Contains(files, "- src: "+license+"\n") {
		t.Error("release archives omit MCP licenses")
	}
	docker, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	image := string(docker)
	if !strings.Contains(image[strings.LastIndex(image, "\nFROM ")+1:], "COPY "+license+" /app/LICENSE.dependencies\n") {
		t.Error("final image omits MCP licenses")
	}
}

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
