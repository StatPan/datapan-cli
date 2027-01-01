package cli

import (
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSyncBackupInstructions(t *testing.T) {
	// Compare reviewed literals with the guide; never execute arbitrary Markdown.
	notes, err := os.ReadFile("../../.github/release-notes.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := strings.ReplaceAll(string(notes), "\r\n", "\n")
	backup := `mkdir -m 700 ./backup && cp -Rp ./cache ./backup/cache`
	restore := `test ! -e ./cache-after && mv ./cache ./cache-after && cp -Rp ./backup/cache ./cache`
	shell := []string{"sh", "-ec"}
	if runtime.GOOS == "windows" {
		shell = []string{"pwsh", "-NoProfile", "-NonInteractive", "-Command"}
		backup = `& {
  $ErrorActionPreference = 'Stop'
  New-Item -ItemType Directory -Path .\backup | Out-Null
  Copy-Item -LiteralPath .\cache -Destination .\backup\cache -Recurse -Force
}`
		restore = `& {
  $ErrorActionPreference = 'Stop'
  if (Test-Path -LiteralPath .\cache-after) { throw '새 보관 이름을 선택하세요.' }
  Move-Item -LiteralPath .\cache -Destination .\cache-after
  Copy-Item -LiteralPath .\backup\cache -Destination .\cache -Recurse -Force
}`
	}
	run := func(script string) {
		t.Helper()
		if !strings.Contains(guide, "\n"+script+"\n```") {
			t.Fatal("release instructions differ from tested commands")
		}
		if out, err := exec.Command(shell[0], append(shell[1:], script)...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", shell[0], err, out)
		}
	}
	t.Chdir(t.TempDir())
	const registry = `[{"id":"999","title":"Synthetic","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://apis.data.go.kr/test/list"}]}]`
	if err := os.WriteFile("registry.json", []byte(registry), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot := func(dir string) map[string]string {
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		result := map[string]string{}
		for _, f := range files {
			b, err := os.ReadFile(filepath.Join(dir, f.Name()))
			if err != nil {
				t.Fatal(err)
			}
			result[f.Name()] = string(b)
		}
		return result
	}
	refresh := func(value string) map[string]string {
		client := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return pacedTestResponse(200, `{"rows":[{"v":"`+value+`"}]}`, ""), nil
		})
		env := fakeEnv{"DATAPAN_REGISTRY_PATH": "registry.json", "DATA_PORTAL_API_KEY": "synthetic"}
		code, out, stderr := runTest([]string{"sync", "999", "--output-dir", "cache", "--json"}, env, client)
		if code != 0 {
			t.Fatalf("sync: %d %s %s", code, out, stderr)
		}
		files := snapshot("cache")
		if len(files) != 5 || !strings.Contains(files["rows.csv"], value) || !strings.Contains(files["rows.json"], value) {
			t.Fatalf("missing updated tables for %s", value)
		}
		return files
	}
	before := refresh("first")
	run(backup)
	after := refresh("next")
	if !maps.Equal(snapshot("backup/cache"), before) {
		t.Fatal("backup changed after sync")
	}
	run(restore)
	if !maps.Equal(snapshot("cache"), before) || !maps.Equal(snapshot("backup/cache"), before) || !maps.Equal(snapshot("cache-after"), after) {
		t.Fatal("restore did not preserve both generations")
	}
}
