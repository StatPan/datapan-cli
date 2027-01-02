package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/StatPan/datapan-cli/internal/datago"
)

// v0.1.48 called the first registry operation when none was named. Two HTTPS
// operations with different required inputs, in both orders, must keep that
// target: a missing condition stops the command instead of switching targets.
func TestDefaultOperationMatchesV048(t *testing.T) {
	opsFor := func(mark string) map[string]string {
		return map[string]string{
			"a": `{"name":"a","endpoint":"https://apis.data.go.kr/test/a","request_params":[{"name":"stationId"` + mark + `}]}`,
			"b": `{"name":"b","endpoint":"https://apis.data.go.kr/test/b"}`,
		}
	}
	direct := [][]string{
		{"get", "999"},
		{"call", "999", "--json"},
		{"save", "999", "--output", "result.csv"},
		{"export", "--format", "csv", "999"},
		{"sync", "999", "--output-dir", "cache"},
	}
	for _, marked := range []bool{false, true} {
		ops := opsFor(map[bool]string{false: "", true: `,"required":true`}[marked])
		for _, order := range []string{"ab", "ba"} {
			for _, filled := range []bool{true, false} {
				first := order[:1]
				t.Run(map[bool]string{false: "unmarked-", true: "required-"}[marked]+order+map[bool]string{true: "-filled", false: "-omitted"}[filled], func(t *testing.T) {
					t.Chdir(t.TempDir())
					registry := `[{"id":"999","title":"Synthetic","provider":"data.go.kr","operations":[` + ops[order[:1]] + `,` + ops[order[1:]] + `]}]`
					if err := os.WriteFile("registry.json", []byte(registry), 0600); err != nil {
						t.Fatal(err)
					}
					env := fakeEnv{"DATAPAN_REGISTRY_PATH": "registry.json", "DATA_PORTAL_API_KEY": "reviewSyntheticOnly"}
					var paths []string
					client := roundTripFunc(func(r *http.Request) (*http.Response, error) {
						paths = append(paths, r.URL.Path)
						return pacedTestResponse(200, `{"data":[{"value":1}]}`, ""), nil
					})
					// Only a declared required condition stops; an unmarked one is sent with a notice.
					stops := marked && first == "a" && !filled
					notice := !marked && first == "a" && !filled
					for _, args := range direct {
						paths = nil
						if filled {
							args = append(append([]string{}, args...), "--param", "stationId=123")
						}
						code, out, stderr := runTest(args, env, client)
						if stops {
							if code == 0 || len(paths) != 0 || !strings.Contains(out+stderr, "stationId") {
								t.Errorf("%v: want stop naming stationId without sending, code=%d paths=%v", args, code, paths)
							}
							continue
						}
						if code != 0 || len(paths) != 1 || paths[0] != "/test/"+first {
							t.Errorf("%v: want one request to v0.1.48 default /test/%s, code=%d paths=%v", args, first, code, paths)
						}
						if notice != strings.Contains(stderr, "필수 여부가 확인되지 않은 입력") || notice && !strings.Contains(stderr, "stationId") {
							t.Errorf("%v: notice=%t stderr=%q", args, notice, stderr)
						}
					}
					for _, args := range [][]string{{"search", "Synthetic", "--json"}, {"show", "999", "--json"}} {
						code, out, _ := runTest(args, env, client)
						var payload struct {
							DefaultOperation string `json:"default_operation"`
							Results          []struct {
								DefaultOperation string `json:"default_operation"`
							} `json:"results"`
						}
						if code != 0 || json.Unmarshal([]byte(out), &payload) != nil {
							t.Fatalf("%v: code=%d", args, code)
						}
						got := payload.DefaultOperation
						if args[0] == "search" && len(payload.Results) == 1 {
							got = payload.Results[0].DefaultOperation
						}
						if got != first {
							t.Errorf("%v: default operation %q, want %q", args, got, first)
						}
					}
					checkTryCommandsPinned(t, env, client, filled)
				})
			}
		}
	}
}

// try may recommend another operation, but every printed command names it.
func checkTryCommandsPinned(t *testing.T, env fakeEnv, client HTTPClient, filled bool) {
	t.Helper()
	args := []string{"try", "Synthetic"}
	if filled {
		args = append(args, "--param", "stationId=123")
	}
	code, out, stderr := runTest(append(append([]string{}, args...), "--json"), env, client)
	var payload struct {
		Operation string            `json:"operation"`
		Commands  map[string]string `json:"commands"`
		NextSteps []struct {
			Command string `json:"command"`
		} `json:"next_steps"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &payload) != nil || payload.Operation == "" || len(payload.Commands) == 0 {
		t.Fatalf("try: code=%d stderr=%q", code, stderr)
	}
	pin := " --operation " + payload.Operation
	for name, command := range payload.Commands {
		if !strings.Contains(command, pin) {
			t.Errorf("try command %s is not pinned: %q", name, command)
		}
	}
	for _, step := range payload.NextSteps {
		if !strings.Contains(step.Command, pin) {
			t.Errorf("try next step is not pinned: %q", step.Command)
		}
	}
	code, text, _ := runTest(args, env, client)
	if code != 0 {
		t.Fatalf("try text: code=%d", code)
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "datapan ") && strings.Contains(line, " 999") && !strings.Contains(line, pin) {
			t.Errorf("try text command is not pinned: %q", line)
		}
	}
}

// A registry "required": false condition never blocks a call v0.1.48 sent;
// "required": true still stops before sending and names the condition.
func TestRegistryRequirednessGatesCall(t *testing.T) {
	for _, tc := range []struct {
		flag  string
		sends bool
	}{{"false", true}, {"true", false}, {"", true}} {
		t.Run("required-"+map[string]string{"": "unmarked"}[tc.flag]+tc.flag, func(t *testing.T) {
			t.Chdir(t.TempDir())
			mark := ""
			if tc.flag != "" {
				mark = `,"required":` + tc.flag
			}
			reg := `[{"id":"999","title":"Synthetic","provider":"data.go.kr","operations":[{"name":"a","endpoint":"https://apis.data.go.kr/test/a","request_params":[{"name":"Q0"` + mark + `},{"name":"sexDvcd"` + mark + `}]}]}]`
			if err := os.WriteFile("registry.json", []byte(reg), 0600); err != nil {
				t.Fatal(err)
			}
			env := fakeEnv{"DATAPAN_REGISTRY_PATH": "registry.json", "DATA_PORTAL_API_KEY": "reviewSyntheticOnly"}
			for _, args := range [][]string{{"get", "999"}, {"call", "999", "--json"}, {"save", "999", "--output", "r.csv"},
				{"export", "--format", "csv", "999"}, {"sync", "999", "--output-dir", "cache"}, {"get", "999", "--operation", "a"}} {
				var paths []string
				client := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					paths = append(paths, r.URL.Path)
					return pacedTestResponse(200, `{"data":[{"value":1}]}`, ""), nil
				})
				code, out, stderr := runTest(args, env, client)
				if tc.sends && (code != 0 || len(paths) != 1 || paths[0] != "/test/a" || strings.Contains(out+stderr, "필수 조건을 입력하세요")) {
					t.Errorf("%v: optional conditions must not block: code=%d paths=%v", args, code, paths)
				}
				if tc.flag == "" && !strings.Contains(stderr, "Q0, sexDvcd") {
					t.Errorf("%v: unmarked empty conditions must be named: %q", args, stderr)
				}
				if tc.flag != "" && strings.Contains(stderr, "필수 여부가 확인되지 않은 입력") {
					t.Errorf("%v: marked conditions need no notice", args)
				}
				if !tc.sends && (code == 0 || len(paths) != 0 || !strings.Contains(out+stderr, "Q0")) {
					t.Errorf("%v: required conditions must stop before sending: code=%d paths=%v", args, code, paths)
				}
			}
		})
	}
}

// Adapters see every empty name before optional ones are dropped, so their
// safe defaults still apply to "required": false conditions as in v0.1.48.
func TestOptionalParamKeepsAdapterDefault(t *testing.T) {
	var spec datago.Spec
	if err := json.Unmarshal([]byte(`{"id":"999","title":"Synthetic","provider":"epost","operations":[{"name":"a","endpoint":"https://openapi.epost.go.kr/test/a","request_params":[{"name":"countPerPage","required":false},{"name":"currentPage","required":false},{"name":"stationId","required":false}]}]}`), &spec); err != nil {
		t.Fatal(err)
	}
	values, missing := callInputs(spec, spec.Operations[0], nil)
	if values["countPerPage"] != "1" || values["currentPage"] != "1" || len(missing) != 0 {
		t.Fatalf("adapter defaults lost: values=%v missing=%v", values, missing)
	}
}
