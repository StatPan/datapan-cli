package cli

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestKeyedCommandsRequireHTTPS(t *testing.T) {
	for _, endpoint := range []string{"http://apis.data.go.kr/demo", "/demo", "https://apis.data.go.kr/demo"} {
		t.Run(endpoint, func(t *testing.T) {
			t.Chdir(t.TempDir())
			registry := fmt.Sprintf(`[{"id":"999","title":"Synthetic","provider":"data.go.kr","operations":[{"name":"items","endpoint":%q,"request_params":[{"name":"serviceKey"}]}]}]`, endpoint)
			if err := os.WriteFile("registry.json", []byte(registry), 0600); err != nil {
				t.Fatal(err)
			}
			env := fakeEnv{"DATAPAN_REGISTRY_PATH": "registry.json", "DATA_PORTAL_API_KEY": "synthetic-only"}
			for _, args := range [][]string{{"get", "999"}, {"call", "999"}, {"export", "--format", "json", "999"}, {"save", "999", "--output", "out.csv"}, {"sync", "999", "--output-dir", "cache"}} {
				calls := 0
				client := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.URL.Scheme != "https" || r.URL.Query().Get("serviceKey") != "synthetic-only" {
						t.Fatal("unexpected transport or missing test value")
					}
					return pacedTestResponse(200, `{"data":[{"value":1}]}`, ""), nil
				})
				code, out, diag := runTest(append(args, "--json"), env, client)
				if strings.Contains(out+diag, "synthetic-only") {
					t.Fatal("unredacted output")
				}
				if strings.HasPrefix(endpoint, "https://") {
					if code != exitOK || calls != 1 {
						t.Errorf("%s positive control: code=%d calls=%d %s", args[0], code, calls, diag)
					}
				} else if code == exitOK || calls != 0 || !strings.Contains(out+diag, errKeyHTTPS.Error()) {
					t.Errorf("%s refusal: code=%d calls=%d %s", args[0], code, calls, out+diag)
				}
			}
			if !strings.HasPrefix(endpoint, "https://") {
				for _, p := range []string{"out.csv", "cache"} {
					if _, err := os.Stat(p); !os.IsNotExist(err) {
						t.Errorf("unexpected output: %s", p)
					}
				}
			}
		})
	}
}

func TestKeyedRedirectStopsAtFirstResponse(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		calls := 0
		client := &http.Client{Transport: healthRedirectTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls != 1 || r.Referer() != "" {
				t.Fatal("unexpected follow-up or Referer")
			}
			response := pacedTestResponse(status, "", "")
			response.Header.Set("Location", "https://other.test/next")
			return response, nil
		})}
		response, err := (app{http: client}).execute(requestPlan{URL: "https://example.test/items?serviceKey=synthetic-only"})
		if err != nil || response.OK || !strings.Contains(response.Message, "공식 HTTPS") {
			t.Fatalf("expected redirect refusal for HTTP %d: %v", status, err)
		}
		if response.StatusCode != status || calls != 1 || client.CheckRedirect != nil {
			t.Fatal("lost original status or changed caller policy")
		}
	}
}
