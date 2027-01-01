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

func TestCommandDecisionMatrix(t *testing.T) {
	const secure = `{"name":"safe","endpoint":"https://apis.data.go.kr/test/safe"}`
	const plain = `{"name":"plain","endpoint":"http://example.test/test/plain"}`
	for _, tc := range []struct {
		name, ops string
		ready     bool
	}{
		{"https", secure, true},
		{"http", plain, false},
		{"mixed", plain + "," + secure, true},
		{"absent", `{"name":"none"}`, false},
		{"missing", `{"name":"safe","endpoint":"https://apis.data.go.kr/test/safe","request_params":[{"name":"stationId"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			registry := `[{"id":"999","title":"Synthetic","provider":"data.go.kr","operations":[` + tc.ops + `]}]`
			if err := os.WriteFile("registry.json", []byte(registry), 0600); err != nil {
				t.Fatal(err)
			}
			env := fakeEnv{"DATAPAN_REGISTRY_PATH": "registry.json", "DATA_PORTAL_API_KEY": "synthetic-only"}
			for _, cmd := range []struct {
				args  []string
				sends bool
			}{
				{[]string{"search", "Synthetic", "--json"}, false},
				{[]string{"show", "999", "--json"}, false},
				{[]string{"try", "Synthetic", "--json"}, false},
				{[]string{"get", "999", "--dry-run", "--json"}, false},
				{[]string{"curl", "999"}, false},
				{[]string{"codegen", "python", "999"}, false},
				{[]string{"codegen", "go", "999"}, false},
				{[]string{"codegen", "node", "999"}, false},
				{[]string{"get", "999"}, true},
				{[]string{"call", "999"}, true},
				{[]string{"save", "999", "--output", "result.csv"}, true},
				{[]string{"export", "--format", "json", "999"}, true},
			} {
				calls := 0
				client := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.URL.Scheme != "https" || r.URL.Host != "apis.data.go.kr" || r.URL.Path != "/test/safe" {
						t.Fatal("wrong destination")
					}
					return pacedTestResponse(200, `{"data":[{"value":1}]}`, ""), nil
				})
				code, out, stderr := runTest(cmd.args, env, client)
				ready := code == 0
				switch cmd.args[0] {
				case "search", "show":
					if tc.name == "mixed" {
						if !strings.Contains(out, `"default_operation": "safe"`) || !strings.Contains(out, `"skipped_operations"`) || !strings.Contains(out, `"reason": "HTTP 전용"`) {
							t.Errorf("%s: incorrect default or skipped JSON", cmd.args[0])
						}
						status, text, _ := runTest(cmd.args[:2], env, client)
						if status != 0 || !strings.Contains(text, "default operation: safe\n") || strings.Contains(text, "default operation: plain") || !strings.Contains(text, "skipped operation: plain (HTTP 전용)") {
							t.Errorf("%s: incorrect default or skipped text", cmd.args[0])
						}
					}
					ready = strings.Contains(out, `"call_ready": true`)
					if code != 0 || !strings.Contains(out, `"call_ready":`) {
						t.Errorf("%v missing readiness", cmd.args)
					}
					if tc.name == "missing" && !strings.Contains(out, "stationId") {
						t.Error("missing condition not shown")
					}
				case "try":
					if ready && !strings.Contains(out, `"operation": "safe"`) {
						t.Error("wrong selection")
					}
				default:
					if ready && !cmd.sends && !strings.Contains(out, "apis.data.go.kr/test/safe") {
						t.Error("wrong preview")
					}
					if tc.name == "missing" && !strings.Contains(out+stderr, "stationId") {
						t.Errorf("%v missing input name", cmd.args)
					}
				}
				want := 0
				if tc.ready && cmd.sends {
					want = 1
				}
				if ready != tc.ready || calls != want {
					t.Errorf("%v ready=%t calls=%d code=%d", cmd.args, ready, calls, code)
				}
				if tc.name == "missing" && cmd.args[0] != "search" && cmd.args[0] != "show" {
					if !strings.Contains(out+stderr, "stationId") {
						t.Errorf("%v missing condition", cmd.args)
					}
					code, _, _ := runTest(append(cmd.args, "stationId=123"), env, client)
					if code != 0 || (calls == 1) != cmd.sends {
						t.Errorf("%v supplied condition code=%d calls=%d", cmd.args, code, calls)
					}
				}
				if tc.name == "mixed" && cmd.args[0] != "search" && cmd.args[0] != "show" {
					calls = 0
					code, out, stderr := runTest(append(cmd.args, "--operation", "plain"), env, client)
					if code == 0 || calls != 0 || !strings.Contains(out+stderr, "HTTPS") {
						t.Errorf("%v replaced explicit choice", cmd.args)
					}
				}
			}
		})
	}
}
