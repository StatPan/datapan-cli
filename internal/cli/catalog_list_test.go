package cli

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestCatalogListStopsWithoutPublishing(t *testing.T) {
	for _, cmd := range []string{"import", "update"} {
		for _, tc := range []struct {
			name   string
			status int
			body   string
			reason string
		}{
			{"429", 429, "private-body", "Retry-After: 17"},
			{"quota", 200, `{"resultCode":23,"msg":"private-body"}`, "Retry-After: 17"},
			{"premature-empty", 200, `{"data":[],"totalCount":123}`, "incomplete or inconsistent"},
			{"changing-total", 200, `{"data":[],"totalCount":121}`, "inconsistent list total"},
		} {
			t.Run(cmd+"/"+tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "registry.json")
				const old = `[{"id":"old","title":"old","provider":"data.go.kr","operations":[]}]`
				if err := os.WriteFile(path, []byte(old), 0600); err != nil {
					t.Fatal(err)
				}
				args := []string{"catalog", cmd, "data-go-kr", "--per-page", "1", "--retries", "3", "--json"}
				if cmd == "import" {
					args = append(args, "--all", "--output", path)
				} else {
					args = append(args, "--apply", "--registry", path)
				}
				synctest.Test(t, func(t *testing.T) {
					start := time.Now()
					calls := 0
					client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
						calls++
						if time.Since(start) != time.Duration(calls-1)*time.Second || req.URL.Query().Get("page") != fmt.Sprint(calls) {
							t.Fatalf("unexpected start: %d %v", calls, time.Since(start))
						}
						if calls == 122 {
							return pacedTestResponse(tc.status, tc.body, "00017"), nil
						}
						return pacedTestResponse(200, fmt.Sprintf(`{"data":[{"list_id":"%d"}],"totalCount":123}`, calls), ""), nil
					})
					code, out, stderr := runTest(args, fakeEnv{"DATA_PORTAL_API_KEY": "private-key"}, client)
					if code != exitRequest || calls != 122 || stderr != "" || strings.Contains(out, "private") {
						t.Fatalf("code=%d starts=%d stdout=%s stderr=%s", code, calls, out, stderr)
					}
					for _, want := range []string{`"ok": false`, `"failed_page": 122`, `"pages_fetched": 121`, `"retries": 0`, `"rows_fetched": 121`, `"total_count": 123`, tc.reason} {
						if !strings.Contains(out, want) {
							t.Errorf("missing %s in %s", want, out)
						}
					}
				})
				if got, err := os.ReadFile(path); err != nil || string(got) != old {
					t.Fatalf("registry changed: %s %v", got, err)
				}
			})
		}
	}
}

func TestCatalogListExplicitDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		client := roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls++
			return pacedTestResponse(200, `{"data":[{"list_id":"1"}],"totalCount":2}`, ""), nil
		})
		code, out, stderr := runTest([]string{"catalog", "import", "data-go-kr", "--all", "--output", "-", "--timeout", "500ms"}, fakeEnv{"DATA_PORTAL_API_KEY": "private"}, client)
		if code != exitRequest || calls != 1 || out != "" || !strings.Contains(stderr, "deadline exceeded") {
			t.Fatalf("code=%d calls=%d stdout=%s stderr=%s", code, calls, out, stderr)
		}
	})
}
