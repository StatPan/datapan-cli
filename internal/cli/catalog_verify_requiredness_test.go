package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/StatPan/datapan-cli/internal/datago"
)

type catalogRequirednessOutput struct {
	Report      datago.VerificationReport       `json:"report"`
	Diagnostics []catalogRequirednessDiagnostic `json:"request_parameter_requiredness"`
}

func readRequirednessOutput(t *testing.T, stdout, stderr string) catalogRequirednessOutput {
	t.Helper()
	var out catalogRequirednessOutput
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("decode command JSON: %v; stderr=%s", err, stderr)
	}
	if strings.Contains(stdout+stderr, catalogFixtureSecret) {
		t.Fatal("synthetic credential leaked")
	}
	return out
}

func TestCatalogRequirednessRejectsUnboundFlagsBeforeIO(t *testing.T) {
	for _, flag := range []string{"false", "true", "null", `"false"`, `false,"required":true`} {
		t.Run(flag, func(t *testing.T) {
			root := t.TempDir()
			registry := "registry.json"
			writeCatalogFixture(t, root, registry, []byte(`[{"id":"100","title":"Fixture","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://apis.data.go.kr/mock/list","request_params":[{"name":"q","required":`+flag+`}]}]}]`))
			noHTTP := roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("unproved metadata reached transport")
				return nil, nil
			})
			output := filepath.Join(root, "report.json")
			path := filepath.Join(root, registry)
			_, stdout, stderr := runTest([]string{"catalog", "verify", "--registry", path, "--output", output, "--json"}, fakeEnv{"DATAPAN_DATA_GO_KR_KEY": catalogFixtureSecret}, noHTTP)
			out := readRequirednessOutput(t, stdout, stderr)
			if len(out.Report.Results) != 1 || out.Report.Results[0].Reason != catalogRequirednessUnavailable || len(out.Diagnostics) != 1 || out.Diagnostics[0].SkipReason != catalogRequirednessUnavailable {
				t.Fatalf("expected preflight binding rejection: %s", stdout)
			}
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			validateSchemaBytesForTest(t, compileRepositorySchemaForTest(t, "datapan.verification.v1.schema.json"), data)
			_, stdout, stderr = runTest([]string{"catalog", "verify", "plan", "--registry", path, "--json"}, fakeEnv{}, noHTTP)
			preview := readRequirednessOutput(t, stdout, stderr)
			if len(preview.Diagnostics) != 1 || preview.Diagnostics[0].SkipReason != catalogRequirednessUnavailable {
				t.Fatalf("planner and execution disagree: %s", stdout)
			}
		})
	}
}

func TestCatalogRequirednessOptionalQueryIsNotRecreated(t *testing.T) {
	const doc = `[{"id":"100","title":"Fixture","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://apis.data.go.kr/mock/list","request_params":[{"name":"q","required":false},{"name":"pageNo","required":true},{"name":"serviceKey","required":true}]}]}]`
	registry, err := datago.DecodeRegistry(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	candidates, _, err := datago.VerificationCandidates(registry, "", "", 0)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("candidate selection: %v", err)
	}
	candidate := candidates[0]
	if _, valid := datago.CatalogVerificationRequiredness(&candidate, map[string]bool{"q": false, "pageNo": true, "serviceKey": true}); !valid || candidate.SkipReason != "" {
		t.Fatalf("optional query did not clear missing gate: %+v", candidate)
	}
	a := app{env: fakeEnv{"DATAPAN_DATA_GO_KR_KEY": catalogFixtureSecret}}
	plan, _, err := a.requestPlanWithInputs(candidate.Spec, candidate.Operation, candidate.Params, &candidate)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.URL, "q=") || !strings.Contains(plan.URL, "pageNo=1") || strings.Contains(plan.RedactedURL, catalogFixtureSecret) {
		t.Fatal("planner recreated an omitted query or failed to redact")
	}
}

// Opt-in exact Registry #979 replay. The fixture directory is an isolated copy
// of the canonical release and its own generator's two-operation batch shard.
func TestCatalogRequirednessRegistry979Replay(t *testing.T) {
	root := os.Getenv("DATAPAN_REQUIREDNESS_REPLAY_ROOT")
	if root == "" {
		t.Skip("requires the isolated #979 Registry producer fixture")
	}
	const conditionalName = "분리배출 장소정보 조회"
	const optionalName = "문화_공연장 데이터 조회"
	if data, err := os.ReadFile(filepath.Join(root, catalogRequirednessPath)); err != nil || catalogScopeSHA(data) != catalogRequirednessSHA256 {
		t.Fatal("exact #979 fixture proof not available")
	}
	for _, tc := range []struct {
		name, registry string
		filters        []string
	}{
		{"canonical-optional", healthOperationPlanSourceRegistryPath, []string{"--ref", "15154966", "--operation", optionalName}},
		{"canonical-conditional", healthOperationPlanSourceRegistryPath, []string{"--ref", "15156866", "--operation", conditionalName}},
		{"producer", ".datapan/runtime-freshness/shard-0/registry.json", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				count++
				q := req.URL.Query()
				if req.URL.Host != "apis.data.go.kr" || req.URL.Path != "/1741000/performance_halls/info" {
					t.Fatalf("unexpected route %s", req.URL.Path)
				}
				if q.Get("serviceKey") != catalogFixtureSecret || q.Get("pageNo") != "1" || q.Get("numOfRows") != "1" || q.Has("cond[BPLC_NM::LIKE]") || q.Has("returnType") {
					t.Fatal("resolved omission/pagination not reflected in wire request")
				}
				return &http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"response":{"header":{"resultCode":"00"}}}`)), Header: http.Header{"Content-Type": {"application/json"}}}, nil
			})
			path := filepath.Join(root, tc.registry)
			output := filepath.Join(t.TempDir(), "report.json")
			args := append([]string{"catalog", "verify", "--registry", path, "--output", output, "--json"}, tc.filters...)
			_, stdout, stderr := runTest(args, fakeEnv{"DATAPAN_DATA_GO_KR_KEY": catalogFixtureSecret}, client)
			out := readRequirednessOutput(t, stdout, stderr)
			wantCalls, wantRows := 1, 1
			if tc.name == "canonical-conditional" {
				wantCalls = 0
			}
			if tc.name == "producer" {
				wantRows = 2
			}
			if count != wantCalls || len(out.Report.Results) != wantRows || len(out.Diagnostics) != wantRows {
				t.Fatalf("calls=%d, results=%d, diagnostics=%d", count, len(out.Report.Results), len(out.Diagnostics))
			}
			for i, d := range out.Diagnostics {
				if d.ProofSHA256 != catalogRequirednessSHA256 || d.OperationID == "" {
					t.Fatal("official proof trace missing")
				}
				switch d.Operation {
				case optionalName:
					if p := d.Parameters["cond[BPLC_NM::LIKE]"]; p.Required || p.Source != "registry" || d.SkipReason != "" {
						t.Fatalf("bad optional trace: %+v", d)
					}
				case conditionalName:
					if out.Report.Results[i].Reason != catalogConditionalRequiredness || !slices.Equal(d.Conditional, []string{"latitude", "longitude"}) || !slices.Equal(d.Missing, []string{"addr"}) {
						t.Fatalf("bad conditional trace: %+v", d)
					}
				default:
					t.Fatalf("unselected operation %q", d.Operation)
				}
			}
			data, err := os.ReadFile(output)
			if err != nil || strings.Contains(string(data), catalogFixtureSecret) {
				t.Fatal("report missing or credential exposed")
			}
			validateSchemaBytesForTest(t, compileRepositorySchemaForTest(t, "datapan.verification.v1.schema.json"), data)
		})
	}
}

func TestCatalogRequirednessRejectsProofOutsideQuery(t *testing.T) {
	for _, fact := range []string{
		`{"location":"path","pointer":"#/paths/~1list/parameters/0/required","required":false}`,
		`{"location":"query","pointer":"#/paths/~1other/parameters/0/required","required":false}`,
		`{"location":"query","pointer":"#/paths/~1list/parameters/0/required","required":null}`,
	} {
		var proof catalogRequirednessProof
		if err := json.Unmarshal([]byte(`{"operation_pointer":"#/paths/~1list/get","parameters":{"q":`+fact+`}}`), &proof); err != nil {
			t.Fatal(err)
		}
		if _, _, valid := proof.queryFlags(); valid {
			t.Fatalf("accepted invalid query proof %s", fact)
		}
	}
	var proof catalogRequirednessProof
	if err := json.Unmarshal([]byte(`{"operation_pointer":"#/paths/~1list/get","parameters":{"q":{"location":"query","pointer":"#/paths/~1list/parameters/0/required","required":false}},"conditional_requirement_hint":null}`), &proof); err != nil {
		t.Fatal(err)
	}
	if _, _, valid := proof.queryFlags(); valid {
		t.Fatal("accepted malformed conditional hint")
	}
}

func TestCatalogRequirednessRegistry979RejectsChangedBatch(t *testing.T) {
	root := os.Getenv("DATAPAN_REQUIREDNESS_REPLAY_ROOT")
	if root == "" {
		t.Skip("requires the isolated #979 Registry producer fixture")
	}
	sandbox := t.TempDir()
	const shard = ".datapan/runtime-freshness/shard-0/"
	for _, name := range []string{"manifest.json", healthOperationPlanSourceRegistryPath, catalogOperationManifestPath, catalogRequirednessPath, shard + catalogBatchName, shard + "registry.json"} {
		in, err := os.Open(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(sandbox, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			in.Close()
			t.Fatal(err)
		}
		out, err := os.Create(path)
		if err != nil {
			in.Close()
			t.Fatal(err)
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		in.Close()
		if copyErr != nil || closeErr != nil {
			t.Fatalf("copy fixture: %v / %v", copyErr, closeErr)
		}
	}
	registry := filepath.Join(sandbox, filepath.FromSlash(shard+"registry.json"))
	data, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	noHTTP := roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("changed batch reached provider transport")
		return nil, nil
	})
	tests := []struct{ name, input string }{
		{"stripped_flags", ""},
		{"contradictory_flag", strings.Replace(string(data), `"required": false`, `"required": true`, 1)},
		{"missing_conditional_identity_and_parameters", ""},
		{"wrong_conditional_identity_and_parameters", ""},
		{"missing_conditional_source_and_parameters", ""},
		{"missing_conditional_identity_parameters_and_plan", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Mutate structurally below so the test does not depend on producer indentation.
			changed := tc.input
			dataset, operation := "15154966", "문화_공연장 데이터 조회"
			if tc.input == "" {
				var rows []map[string]any
				if err := json.Unmarshal(data, &rows); err != nil {
					t.Fatal(err)
				}
				for _, row := range rows {
					for _, op := range row["operations"].([]any) {
						entry := op.(map[string]any)
						if tc.name == "stripped_flags" {
							for _, p := range entry["request_params"].([]any) {
								delete(p.(map[string]any), "required")
							}
						} else if row["id"] == "15156866" {
							dataset, operation = "15156866", "분리배출 장소정보 조회"
							delete(entry, "request_params")
							switch tc.name {
							case "missing_conditional_source_and_parameters":
								delete(entry, "source")
							case "wrong_conditional_identity_and_parameters":
								entry["source"].(map[string]any)["raw"].(map[string]any)["operation_seq"] = "65761"
							default:
								delete(entry["source"].(map[string]any)["raw"].(map[string]any), "operation_seq")
							}
						}
					}
				}
				encoded, err := json.Marshal(rows)
				if err != nil {
					t.Fatal(err)
				}
				changed = string(encoded)
			}
			if changed == string(data) {
				t.Fatal("fixture mutation did not change the projection")
			}
			if err := os.WriteFile(registry, []byte(changed), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.name == "missing_conditional_identity_parameters_and_plan" {
				if err := os.Remove(filepath.Join(sandbox, filepath.FromSlash(shard+catalogBatchName))); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"catalog", "verify", "--registry", registry, "--ref", dataset, "--operation", operation, "--json"}
			var stdout, stderr bytes.Buffer
			Run(args, &stdout, &stderr, forbidCredentialLookup{t}, noHTTP)
			out := readRequirednessOutput(t, stdout.String(), stderr.String())
			if len(out.Report.Results) != 1 || out.Report.Results[0].Reason != catalogRequirednessUnavailable {
				t.Fatalf("unexpected changed batch result: %v", out.Report.Results)
			}
		})
	}
}

func TestCatalogRequirednessLegacyWire(t *testing.T) {
	var records []string
	for _, p := range []struct {
		name, params, smoke string
		send                bool
	}{
		{"none", `[]`, `{}`, true},
		{"paging", `[{"name":"serviceKey"},{"name":"numOfRows"},{"name":"pageNo"},{"name":"_type"}]`, `{}`, true},
		{"smoke", `[{"name":"year"},{"name":"region"},{"name":"format"}]`, `{"region":"서울","format":"a+b"}`, true},
		{"defaultyear", `[{"name":"year"}]`, `{}`, true},
		{"missing", `[{"name":"region"}]`, `{}`, false},
		{"whitespace", `[{"name":"region"}]`, `{"region":" "}`, false},
	} {
		d := t.TempDir()
		path := filepath.Join(d, "registry.json")
		data := fmt.Sprintf(`[{"id":"100","title":"test","provider":"data.go.kr","priority":"P2","operations":[{"name":"list","endpoint":"https://apis.data.go.kr/100/list?existing=A%%2BB","request_params":%s}],"smoke":{"operation":"list","params":%s}}]`, p.params, p.smoke)
		if e := os.WriteFile(path, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
		physical := 0
		c := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			physical++
			headers, _ := json.Marshal(req.Header)
			records = append(records, fmt.Sprintf("%s:%s:%s:%s", p.name, req.Method, req.URL.String(), headers))
			return &http.Response{StatusCode: 200, Request: req, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"response":{"header":{"resultCode":"00"}}}`))}, nil
		})
		_, o, e := runTest([]string{"catalog", "verify", "--registry", path, "--json"}, fakeEnv{"DATA_GO_KR_SERVICE_KEY": "SYNTHETIC-KEY"}, c)
		if strings.Contains(o+e, "SYNTHETIC-KEY") {
			t.Fatal("redaction")
		}
		if (physical == 1) != p.send {
			t.Errorf("%s calls=%d", p.name, physical)
		}
		if !p.send {
			records = append(records, p.name+":skipped")
		}
	}
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(records, "\n")))); got != "16c4d74568925372c1d9872b6a090eb5960db4a3cdd54a35561066db923e95ef" {
		t.Fatalf("wire changed from v0.1.45: %s", got)
	}
}

type forbidCredentialLookup struct{ t *testing.T }

func (e forbidCredentialLookup) LookupEnv(name string) (string, bool) {
	for _, group := range credentialGroups {
		if slices.Contains(group.EnvNames, name) {
			e.t.Fatal("unbound producer operation reached credential lookup")
		}
	}
	return "", false
}

func TestCatalogRequirednessProducerMustProveAbsence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		provenance bool
		mutation   string
		blocked    bool
	}{
		{"bound_absent_only", true, "", false},
		{"legacy_absent_only", false, "missing_key", false},
		{"missing_key", true, "missing_key", true},
		{"missing_batch_plan", true, "missing_batch_plan", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCatalogAssertionFixture(t, false)
			if tc.provenance {
				artifacts := f.manifest["artifacts"].([]releaseManifestArtifact)
				f.manifest["artifacts"] = append(artifacts, releaseManifestArtifact{
					Path: catalogRequirednessPath, Kind: "provenance", SHA256: catalogRequirednessSHA256, Bytes: 859593,
				})
				f.manifest["artifact_count"] = len(artifacts) + 1
				writeCatalogFixture(t, f.root, "manifest.json", f.manifest)
			}
			switch tc.mutation {
			case "missing_key":
				data, err := os.ReadFile(f.registry)
				if err != nil {
					t.Fatal(err)
				}
				var rows []map[string]any
				if err := json.Unmarshal(data, &rows); err != nil {
					t.Fatal(err)
				}
				entry := rows[0]["operations"].([]any)[0].(map[string]any)
				delete(entry, "request_params")
				delete(entry["source"].(map[string]any)["raw"].(map[string]any), "operation_seq")
				path, err := filepath.Rel(f.root, f.registry)
				if err != nil {
					t.Fatal(err)
				}
				writeCatalogFixture(t, f.root, filepath.ToSlash(path), rows)
			case "missing_batch_plan":
				if err := os.Remove(filepath.Join(f.root, filepath.FromSlash(f.batchPath))); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.blocked {
				result := runCatalogAssertionFixture(t, f, catalogFixturePayload("A-OK", false), http.StatusOK)
				if result.Reason == catalogRequirednessUnavailable {
					t.Fatal("metadata-free row did not retain the legacy request path")
				}
				return
			}
			var stdout, stderr bytes.Buffer
			noHTTP := roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("batch escaped preflight"); return nil, nil })
			Run([]string{"catalog", "verify", "--registry", f.registry, "--json"}, &stdout, &stderr, forbidCredentialLookup{t}, noHTTP)
			out := readRequirednessOutput(t, stdout.String(), stderr.String())
			if len(out.Report.Results) != 1 || out.Report.Results[0].Reason != catalogRequirednessUnavailable {
				t.Fatalf("unbound producer row did not fail closed: %+v", out.Report.Results)
			}
		})
	}
}
