package cli

import (
	"encoding/json"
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
	const plain = `{"name":"plain","endpoint":"http://example.test/plain"}`
	for _, tc := range []struct {
		name, ops string
		ready     bool
		refusal   string
	}{
		{"https", secure, true, ""},
		{"http", plain, false, errKeyHTTPS.Error()},
		{"mixed", plain + "," + secure, false, ""},
		{"absent", `{"name":"none"}`, false, ""},
		{"missing", `{"name":"safe","endpoint":"https://apis.data.go.kr/test/safe","request_params":[{"name":"stationId","required":true}]}`, false, "stationId"},
		// Unmarked is not required: sent as v0.1.48 did, with a notice.
		{"unmarked", `{"name":"safe","endpoint":"https://apis.data.go.kr/test/safe","request_params":[{"name":"stationId"}]}`, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			registry := `[{"id":"999","title":"Synthetic","provider":"data.go.kr","operations":[` + tc.ops + `]}]`
			if err := os.WriteFile("registry.json", []byte(registry), 0600); err != nil {
				t.Fatal(err)
			}
			env := fakeEnv{"DATAPAN_REGISTRY_PATH": "registry.json", "DATA_PORTAL_API_KEY": "reviewSyntheticOnly"}
			if tc.name == "http" || tc.name == "mixed" {
				checkReview286Guidance(t, env, tc.name == "mixed")
			}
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
				if tc.refusal != "" && !strings.Contains(out+stderr, tc.refusal) {
					t.Errorf("%v missing refusal: %q", cmd.args, tc.refusal)
				}
				ready := code == 0
				switch cmd.args[0] {
				case "search", "show":
					if tc.name == "mixed" {
						if !strings.Contains(out, `"default_operation": "plain"`) || !strings.Contains(out, `"default_callable": false`) || !strings.Contains(out, `"reason": "HTTP 전용"`) {
							t.Errorf("%s: incorrect default or skipped JSON", cmd.args[0])
						}
						status, text, _ := runTest(cmd.args[:2], env, client)
						if status != 0 || !strings.Contains(text, "default operation: plain\n") || !strings.Contains(text, "--operation safe") || !strings.Contains(text, "skipped operation: plain (HTTP 전용)") {
							t.Errorf("%s: incorrect default or skipped text", cmd.args[0])
						}
					}
					// Readiness of the default operation, i.e. what an unpinned get would do.
					var payload struct {
						Results []struct {
							CallReady *bool `json:"call_ready"`
						} `json:"results"`
						Operations []struct {
							Name      string `json:"name"`
							CallReady *bool  `json:"call_ready"`
						} `json:"operations"`
					}
					if err := json.Unmarshal([]byte(out), &payload); err != nil || code != 0 {
						t.Fatalf("%v: code=%d err=%v", cmd.args, code, err)
					}
					var flag *bool
					if cmd.args[0] == "search" && len(payload.Results) == 1 {
						flag = payload.Results[0].CallReady
					} else if cmd.args[0] == "show" && len(payload.Operations) > 0 {
						flag = payload.Operations[0].CallReady
						if tc.name == "mixed" && (len(payload.Operations) != 2 || payload.Operations[1].Name != "safe" || payload.Operations[1].CallReady == nil || !*payload.Operations[1].CallReady) {
							t.Errorf("show: explicit safe operation should stay callable")
						}
					}
					if flag == nil {
						t.Fatalf("%v missing readiness", cmd.args)
					}
					ready = *flag
				case "try":
					var payload struct{ Operation string }
					if ready && (json.Unmarshal([]byte(out), &payload) != nil || payload.Operation != "safe") {
						t.Error("wrong selection")
					}
				default:
					if ready && !cmd.sends && !strings.Contains(out, "apis.data.go.kr/test/safe") {
						t.Error("wrong preview")
					}
				}
				want := 0
				if tc.ready && cmd.sends {
					want = 1
				}
				if ready != (tc.ready || tc.name == "mixed" && cmd.args[0] == "try") || calls != want {
					t.Errorf("%v ready=%t calls=%d code=%d", cmd.args, ready, calls, code)
				}
				if tc.name == "unmarked" && cmd.sends && !strings.Contains(stderr, "필수 여부가 확인되지 않은 입력") || tc.name == "unmarked" && cmd.sends && !strings.Contains(stderr, "stationId") {
					t.Errorf("%v: unmarked empty condition must be named in a notice", cmd.args)
				}
				if tc.name == "missing" && cmd.args[0] != "search" && cmd.args[0] != "show" {
					if code == 0 || calls != 0 || !strings.Contains(out+stderr, "stationId") {
						t.Errorf("%v must name the missing condition before sending: code=%d calls=%d", cmd.args, code, calls)
					}
					calls = 0
					code, _, _ := runTest(append(append([]string{}, cmd.args...), "--param", "stationId=123"), env, client)
					if code != 0 || (calls == 1) != cmd.sends {
						t.Errorf("%v supplied condition code=%d calls=%d", cmd.args, code, calls)
					}
				}
				if tc.name == "mixed" && cmd.args[0] != "search" && cmd.args[0] != "show" {
					if cmd.args[0] != "try" && (code == 0 || calls != 0 || !strings.Contains(out+stderr, "--operation safe")) {
						t.Errorf("%v must stop on the HTTP default and name the safe operation: code=%d calls=%d", cmd.args, code, calls)
					}
					calls = 0
					code, out, stderr := runTest(append(append([]string{}, cmd.args...), "--operation", "plain"), env, client)
					if code == 0 || calls != 0 || !strings.Contains(out+stderr, errKeyHTTPS.Error()) {
						t.Errorf("%v replaced explicit choice", cmd.args)
					}
					calls = 0
					code, _, _ = runTest(append(append([]string{}, cmd.args...), "--operation", "safe"), env, client)
					if code != 0 || (calls == 1) != cmd.sends {
						t.Errorf("%v explicit safe operation code=%d calls=%d", cmd.args, code, calls)
					}
				}
			}
		})
	}
}

// Additional command rows from the independent TestReview286Guidance.
func checkReview286Guidance(t *testing.T, env fakeEnv, mixed bool) {
	t.Helper()
	for _, args := range [][]string{
		{"use", "999"},
		{"kit", "999", "--output-dir", "kit"},
		{"params", "999", "--output", "params.json"},
		{"try", "Synthetic"},
		{"try", "Synthetic", "--any"},
		{"get", "999", "--dry-run"},
		{"sync", "999", "--output-dir", "cache"},
		{"export", "--format", "postman", "999", "--output", "postman.json"},
		{"export", "--format", "openapi", "999", "--output", "openapi.json"},
	} {
		for _, explicit := range []bool{false, true} {
			cmd := append([]string{}, args...)
			if explicit {
				cmd = append(cmd, "--operation", "plain")
			}
			calls := 0
			mock := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Scheme != "https" || r.URL.Host != "apis.data.go.kr" || r.URL.Path != "/test/safe" {
					t.Fatal("unexpected destination")
				}
				return pacedTestResponse(200, `{"data":[{"value":1}]}`, ""), nil
			})
			status, out, diag := runTest(append(cmd, "--json"), env, mock)
			if !mixed || explicit || args[0] != "try" {
				if args[0] == "try" {
					code, text, stderr := runTest(cmd, env, mock)
					if code == 0 || !strings.Contains(text+stderr, errKeyHTTPS.Error()) {
						t.Errorf("%v: missing HTTPS guidance in text mode", cmd)
					}
				}
				if status == 0 || calls != 0 || !strings.Contains(out+diag, errKeyHTTPS.Error()) {
					t.Errorf("%v: expected HTTPS refusal and alternative, status=%d calls=%d", cmd, status, calls)
				}
				continue
			}
			want := 0
			if args[0] == "sync" {
				want = 1
			}
			if status != 0 || calls != want {
				t.Errorf("%v: status=%d calls=%d", cmd, status, calls)
			}
			switch args[0] {
			case "use", "kit", "params", "try":
				var payload struct{ Operation string }
				if err := json.Unmarshal([]byte(out), &payload); err != nil || payload.Operation != "safe" {
					t.Errorf("%v: expected safe default", cmd)
				}
			}
		}
	}
}
