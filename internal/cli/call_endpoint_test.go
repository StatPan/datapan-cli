package cli

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestEffectiveCallEndpoint(t *testing.T) {
	const name = "비급여항목병원목록(16.2월이전)"
	const target = "https://apis.data.go.kr/B551182/nonPaymentDamtInfoService/getNonPaymentItemHospList"
	for _, tc := range []struct {
		label, operation, source string
		ready                    bool
	}{
		{"official", name, "", true}, {"unmatched", "other", "", false}, {"http only", name, "http://example.test/items", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Chdir(t.TempDir())
			registry := fmt.Sprintf(`[{"id":"15001700","title":"Synthetic","provider":"data.go.kr","operations":[{"name":%q,"endpoint":%q,"request_params":[{"name":"serviceKey"}]}]}]`, tc.operation, tc.source)
			if err := os.WriteFile("registry.json", []byte(registry), 0600); err != nil {
				t.Fatal(err)
			}
			env := fakeEnv{"DATAPAN_REGISTRY_PATH": "registry.json", "DATA_PORTAL_API_KEY": "synthetic-only"}
			for _, args := range [][]string{{"search", "Synthetic"}, {"show", "15001700"}} {
				code, out, _ := runTest(append(args, "--json"), env, nil)
				for _, field := range []string{"callable", "call_ready"} {
					if code != 0 || !strings.Contains(out, fmt.Sprintf(`"%s": %t`, field, tc.ready)) || strings.Contains(out, fmt.Sprintf(`"%s": %t`, field, !tc.ready)) {
						t.Errorf("%s: expected %s=%t (code %d)", args[0], field, tc.ready, code)
					}
				}
				if args[0] == "show" && tc.ready && !strings.Contains(out, target) {
					t.Error("missing official address")
				}
			}
			for _, flag := range []string{"--callable", "--call-ready"} {
				code, out, _ := runTest([]string{"search", "Synthetic", flag, "--json"}, env, nil)
				if code != 0 || strings.Contains(out, `"id": "15001700"`) != tc.ready {
					t.Errorf("search %s inconsistent: code %d", flag, code)
				}
			}
			for _, args := range [][]string{{"try", "Synthetic"}, {"try", "Synthetic", "--any"}} {
				code, out, _ := runTest(append(args, "--json"), env, nil)
				if (code == 0) != tc.ready || tc.ready && !strings.Contains(out, `"operation": "`+name+`"`) {
					t.Errorf("%v selection: code %d", args, code)
				}
			}
			for _, args := range [][]string{{"get", "15001700"}, {"call", "15001700"}, {"export", "--format", "json", "15001700"}, {"save", "15001700", "--output", "out.csv"}} {
				calls := 0
				client := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if !tc.ready || r.URL.Scheme+"://"+r.URL.Host+r.URL.Path != target {
						t.Fatal("unexpected destination")
					}
					return pacedTestResponse(200, `{"data":[{"value":1}]}`, ""), nil
				})
				code, _, _ := runTest(append(args, "--json"), env, client)
				if (code == 0) != tc.ready || tc.ready && calls != 1 || !tc.ready && calls != 0 {
					t.Errorf("%s: code=%d calls=%d", args[0], code, calls)
				}
			}
		})
	}
}
