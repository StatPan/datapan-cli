package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/StatPan/datapan-cli/internal/datago"
)

const (
	catalogFixtureEndpoint = "https://apis.data.go.kr/100/list"
	catalogFixtureSecret   = "local-fixture-key"
	catalogFixtureID       = "5627942fc456d69230e6097c1fa98fe72c74ca34b01cf5b488af039323f25abf"
)

type catalogAssertionFixture struct {
	root, registry                         string
	assertion, batch, document, manifest   map[string]any
	assertionPath, documentPath, batchPath string
	sourceMeta, operationMeta, policyMeta  releaseManifestArtifact
}

func TestCatalogVerifyDeclaredProviderCodes(t *testing.T) {
	tests := []struct {
		name, body, reason string
		status             int
		change             func(*testing.T, *catalogAssertionFixture)
	}{
		{name: "documented string", body: `{"ok":true,"resultCode":"PASS"}`},
		{name: "documented integer", body: `{"ok":true,"resultCode":200}`, change: func(t *testing.T, f *catalogAssertionFixture) { f.rebindSuccessCode(t, "integer", 200, false) }},
		{name: "integer not coerced from string", body: `{"ok":true,"resultCode":"200"}`, reason: "response_provider_code_unknown", change: func(t *testing.T, f *catalogAssertionFixture) { f.rebindSuccessCode(t, "integer", 200, false) }},
		{name: "official success example", body: `{"ok":true,"resultCode":"C00"}`, change: func(t *testing.T, f *catalogAssertionFixture) { f.rebindSuccessCode(t, "string", "C00", true) }},
		{name: "canonical explicit registry", body: `{"ok":true,"resultCode":"PASS"}`, change: func(_ *testing.T, f *catalogAssertionFixture) {
			f.registry = filepath.Join(f.root, healthOperationPlanSourceRegistryPath)
		}},
		{name: "provider error", body: `{"err":true,"resultCode":"DENY"}`, reason: "response_provider_error"},
		{name: "error wins across competing selectors", body: `{"ok":true,"err":true,"resultCode":"PASS","errorCode":"DENY"}`, reason: "response_provider_error", change: func(t *testing.T, f *catalogAssertionFixture) {
			f.rebindCodePath(t, 1, "#/errorCode")
		}},
		{name: "missing code", body: `{"ok":true}`, reason: "response_provider_code_unknown"},
		{name: "wrong type", body: `{"ok":true,"resultCode":200}`, reason: "response_provider_code_unknown"},
		{name: "implicit 200 rejected", body: `{"ok":true,"resultCode":"200"}`, reason: "response_provider_code_unknown"},
		{name: "implicit C00 rejected", body: `{"ok":true,"resultCode":"C00"}`, reason: "response_provider_code_unknown"},
		{name: "implicit 0000 rejected", body: `{"ok":true,"resultCode":"0000"}`, reason: "response_provider_code_unknown"},
		{name: "implicit OK rejected", body: `{"ok":true,"resultCode":"OK"}`, reason: "response_provider_code_unknown"},
		{name: "implicit 00 rejected for bound assertion", body: `{"ok":true,"resultCode":"00"}`, reason: "response_provider_code_unknown"},
		{name: "wrong path", body: `{"ok":true,"response":{"resultCode":"PASS"}}`, reason: "response_provider_code_unknown"},
		{name: "wrong HTTP status", body: `{"ok":true,"resultCode":"PASS"}`, status: 503, reason: "response_status_not_accepted"},
		{name: "duplicate payload key", body: `{"ok":true,"resultCode":"DENY","resultCode":"PASS"}`, reason: "response_payload_invalid"},
		{name: "another operation", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.assertion["operation_identity"].(map[string]any)["operation_id"] = strings.Repeat("1", 64)
			f.writeManifest(t)
		}},
		{name: "different dataset", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.assertion["operation_identity"].(map[string]any)["dataset_id"] = "101"
			f.writeManifest(t)
		}},
		{name: "different upstream operation key", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.assertion["operation_identity"].(map[string]any)["upstream_operation_key"] = "101"
			f.writeManifest(t)
		}},
		{name: "different source", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.assertion["source_binding"].(map[string]any)["protocol"] = "SOAP"
			f.writeManifest(t)
		}},
		{name: "different review", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.assertion["review"].(map[string]any)["reviewed_by"] = "ACME fixture change"
			f.writeManifest(t)
		}},
		{name: "different document identity", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.document["identity"].(map[string]any)["operation_name"] = "Unrelated name"
			f.rebindDocument(t)
		}},
		{name: "differently documented values", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			fixtureSourceCodes(f.document, 0)["success_values"].(map[string]any)["values"] = []any{"DIFFERENT"}
			f.rebindDocument(t)
		}},
		{name: "tampered assertion digest", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			writeCatalogFixture(t, f.root, f.assertionPath, []byte(`{}`))
		}},
		{name: "missing assertion file", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			if err := os.Remove(filepath.Join(f.root, f.assertionPath)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "undeclared artifact file not trusted", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.manifest["artifacts"] = []releaseManifestArtifact{f.sourceMeta, f.operationMeta, f.policyMeta}
			f.manifest["artifact_count"] = 3
			writeCatalogFixture(t, f.root, "manifest.json", f.manifest)
		}},
		{name: "missing batch plan", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			if err := os.Remove(filepath.Join(f.root, f.batchPath)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "missing operation binding", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.batch["operations"].([]map[string]any)[0]["contract_binding"] = nil
			writeCatalogFixture(t, f.root, f.batchPath, f.batch)
		}},
		{name: "wrong batch digest", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.batch["registry_snapshot"].(map[string]any)["operation_manifest_sha256"] = strings.Repeat("a", 64)
			writeCatalogFixture(t, f.root, f.batchPath, f.batch)
		}},
		{name: "wrong batch selection", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.batch["operations"].([]map[string]any)[0]["operation_seq"] = "11"
			writeCatalogFixture(t, f.root, f.batchPath, f.batch)
		}},
		{name: "modified batch operation", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			data, err := os.ReadFile(f.registry)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.registry, []byte(strings.ReplaceAll(string(data), `/100/list`, `/100/tampered`)), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "observation only", body: `{"ok":true,"resultCode":"00"}`, reason: "response_semantics_unestablished", change: func(t *testing.T, f *catalogAssertionFixture) {
			f.assertion["assertion"] = map[string]any{"mode": "observation_only"}
			f.writeManifest(t)
		}},
		{name: "same Registry without a selected assertion", body: `{"resultCode":"00"}`, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.manifest["artifacts"] = []releaseManifestArtifact{f.sourceMeta, f.operationMeta, f.policyMeta}
			f.manifest["artifact_count"] = 3
			writeCatalogFixture(t, f.root, "manifest.json", f.manifest)
			if err := os.Remove(filepath.Join(f.root, f.assertionPath)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "unrelated legacy behavior", body: `{"resultCode":"00"}`, change: func(t *testing.T, f *catalogAssertionFixture) {
			data, err := os.ReadFile(f.registry)
			if err != nil {
				t.Fatal(err)
			}
			writeCatalogFixture(t, f.root, "standalone.json", data)
			f.registry = filepath.Join(f.root, "standalone.json")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newCatalogAssertionFixture(t)
			if tc.change != nil {
				tc.change(t, f)
			}
			body := tc.body
			if body == "" {
				body = `{"ok":true,"resultCode":"PASS"}`
			}
			status := tc.status
			if status == 0 {
				status = http.StatusOK
			}
			result := runCatalogAssertionFixture(t, f, catalogFixturePayload(body, tc.name != "same Registry without a selected assertion"), status)
			if tc.reason == "" {
				if result.Status != "verified" {
					t.Fatalf("want verified, got %+v", result)
				}
			} else if result.Status != "failed" || result.Reason != tc.reason {
				t.Fatalf("want failed/%s, got %+v", tc.reason, result)
			}
		})
	}
}

func runCatalogAssertionFixture(t *testing.T, f *catalogAssertionFixture, body string, httpStatus int) datago.VerificationResult {
	t.Helper()
	requests := 0
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.Host != "apis.data.go.kr" || req.URL.Query().Get("serviceKey") != catalogFixtureSecret {
			t.Fatal("unexpected mocked request")
		}
		return &http.Response{Request: req, StatusCode: httpStatus, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": {"application/json"}}}, nil
	})
	output := filepath.Join(f.root, "verification.json")
	code, stdout, stderr := runTest([]string{"catalog", "verify", "--registry", f.registry, "--output", output, "--json"}, fakeEnv{"DATAPAN_DATA_GO_KR_KEY": catalogFixtureSecret}, client)
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("missing report: code=%d stdout=%s stderr=%s: %v", code, stdout, stderr, err)
	}
	if strings.Contains(stdout+stderr+string(data), catalogFixtureSecret) || (filepath.Base(f.registry) != "standalone.json" && strings.Contains(stdout+stderr+string(data), "body-marker")) {
		t.Fatal("credential or response value leaked")
	}
	var report datago.VerificationReport
	if err := json.Unmarshal(data, &report); err != nil || len(report.Results) != 1 || requests != 1 {
		t.Fatalf("bad report or request count (%d): code=%d stdout=%s stderr=%s: %v", requests, code, stdout, stderr, err)
	}
	result := report.Results[0]
	if (result.Status == "verified" && code != exitOK) || (result.Status == "failed" && code != exitRequest) {
		t.Fatalf("unexpected exit %d for status %s", code, result.Status)
	}
	return result
}

func newCatalogAssertionFixture(t *testing.T) *catalogAssertionFixture {
	t.Helper()
	f := &catalogAssertionFixture{root: t.TempDir(), batchPath: ".datapan/runtime-freshness/shard-0/batch-plan.json", assertionPath: healthOperationResponseAssertionArtifactPathPrefix + catalogFixtureID + ".json", documentPath: "reports/operation-document-evidence/v2/100-10.json"}
	f.registry = filepath.Join(f.root, ".datapan/runtime-freshness/shard-0/registry.json")
	snapshot := []byte(`[{"id":"100","title":"Fixture provider","provider":"data.go.kr","priority":"P2","operations":[{"name":"List records","endpoint":"` + catalogFixtureEndpoint + `","request_params":[{"name":"serviceKey"}],"source":{"system":"data.go.kr","raw":{"operation_seq":10}}}]}]`)
	f.sourceMeta = writeCatalogFixture(t, f.root, healthOperationPlanSourceRegistryPath, snapshot)
	f.sourceMeta.Kind = "registry"
	writeCatalogFixture(t, f.root, ".datapan/runtime-freshness/shard-0/registry.json", snapshot)
	f.operationMeta = writeCatalogFixture(t, f.root, catalogOperationManifestPath, map[string]any{
		"schema_version": "datapan.data-go-kr-operation-manifest.v1", "source_snapshot": fixtureArtifactRef(f.sourceMeta),
		"operations": []any{map[string]any{"operation_id": catalogFixtureID, "protocol": "REST", "provenance": map[string]any{"provider": "data.go.kr", "source_system": "data.go.kr", "dataset_id": "100", "operation_name": "List records", "upstream_operation_key": "10"}, "transport": map[string]any{"endpoint": catalogFixtureEndpoint, "method": "GET"}}},
	})
	f.operationMeta.Kind = "data_go_kr_operation_manifest"
	batchDigest := map[string]any{"source_sha256": f.sourceMeta.SHA256, "operation_manifest_sha256": f.operationMeta.SHA256}
	f.batch = map[string]any{"schema_version": "datapan.runtime-freshness-batch.v1", "registry": f.sourceMeta.Path, "registry_snapshot": batchDigest, "operations": []map[string]any{{
		"identity_key": "data_go_kr:100:10", "dataset_id": "100", "operation": "List records", "operation_seq": "10", "contract_binding": map[string]any{"schema_version": "datapan.runtime-freshness-plan-contract-binding.v1", "identity_key": "data_go_kr:100:10", "source_id": "data_go_kr", "dataset_id": "100", "operation_key": "10", "source_snapshot_sha256": f.sourceMeta.SHA256, "operation_manifest_sha256": f.operationMeta.SHA256},
	}}}
	writeCatalogFixture(t, f.root, f.batchPath, f.batch)
	review := map[string]any{"review_ref": "https://example.test/review", "reviewed_by": "Fixture review", "rationale": "An offline, source-scoped assertion fixture."}
	branches, profiles, sourceBranches := catalogFixtureBranches()
	f.policyMeta = writeCatalogFixture(t, f.root, healthOperationPolicyArtifactPath, map[string]any{"schema_version": "datapan.operation-observation-policy.v1", "artifact_kind": "operation_observation_policy_set", "policies": []any{}, "profiles": []any{map[string]any{
		"profile_id": "catalog-test", "review": review, "selector": map[string]any{"source_id": "data_go_kr", "provider": "data.go.kr", "protocol": "REST", "effect": "read_only", "method": "GET", "authentication": map[string]any{"requirement": "required", "mechanism": "service_key", "placement": "query", "parameter_name": "serviceKey"}}, "request": map[string]any{"parameter_strategies": []any{}, "omit_unmapped_optional_parameters": true, "limits": map[string]any{"request_budget": 1, "timeout_ms": 1000, "max_request_bytes": 4096, "max_response_bytes": 4096}, "response": map[string]any{"payload_kind": "json", "branches": profiles}},
	}}})
	f.policyMeta.Kind = "operation_observation_policy"
	docBytes, err := os.ReadFile("testdata/operation-observation-plan/operation-document-evidence-v2-example.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(docBytes, &f.document); err != nil {
		t.Fatal(err)
	}
	identity := map[string]any{"dataset_id": "100", "operation_id": catalogFixtureID, "operation_name": "List records", "upstream_operation_key": "10"}
	for key, value := range identity {
		f.document["identity"].(map[string]any)[key] = value
	}
	f.document["response_contract"].(map[string]any)["success_branches"] = sourceBranches
	for i, branch := range branches {
		branch["review_refs"] = []any{fixtureEvidenceRef(f.policyMeta, fmt.Sprintf("#/profiles/0/request/response/branches/%d", i), "reviewed_policy")}
	}
	f.assertion = map[string]any{"schema_version": "datapan.operation-response-assertion.v2", "artifact_kind": "operation_response_assertion", "source_binding": map[string]any{"source_id": "data_go_kr", "provider": "data.go.kr", "protocol": "REST"}, "operation_identity": identity, "review": review, "assertion": map[string]any{"payload_kind": "json", "branches": branches}}
	f.rebindDocument(t)
	docCheck, _ := os.ReadFile(filepath.Join(f.root, f.documentPath))
	if _, err := decodeHealthOperationDocumentEvidence(docCheck); err != nil {
		t.Fatal(err)
	}
	assertCheck, _ := os.ReadFile(filepath.Join(f.root, f.assertionPath))
	if err := validateHealthOperationResponseAssertionArtifactSchema(assertCheck); err != nil {
		t.Fatal(err)
	}
	return f
}

func catalogFixtureBranches() (branches, profiles, sources []map[string]any) {
	for i, id := range []string{"success", "provider_error"} {
		name, codeField, text := "ok", "success_values", "PASS"
		if i == 1 {
			name, codeField, text = "err", "error_values", "DENY"
		}
		value := map[string]any{"status": "documented", "values": []any{text}, "source_refs": []any{}}
		noValue := map[string]any{"status": "not_applicable", "values": []any{}, "source_refs": []any{}}
		path := map[string]any{"kind": "json_pointer", "value": "#/resultCode"}
		codeFact := map[string]any{"status": "documented", "evidence_strength": "explicit_documentation", "path": path, "value_type": "string", "success_values": noValue, "error_values": noValue, "source_refs": []any{}}
		codeFact[codeField] = value
		sources = append(sources, map[string]any{
			"http_status_code": 200, "schema_variant": map[string]any{"kind": "oneOf", "index": i},
			"payload":           map[string]any{"status": "documented", "kind": "json", "media_types": []string{"application/json"}, "source_refs": []any{}},
			"schema_shape":      map[string]any{"status": "complete", "source_refs": []any{}},
			"schema_source":     map[string]any{"status": "documented", "json_pointer": "#/examples", "source_refs": []any{}},
			"root_shape":        map[string]any{"status": "documented", "kind": "object", "qname": nil, "source_refs": []any{}},
			"documented_fields": []any{}, "required_fields": []any{}, "coded_result_field_inventory": map[string]any{"status": "complete", "candidates": []any{}, "source_refs": []any{}},
			"result_collection":     map[string]any{"status": "not_applicable", "value_type": nil, "path": nil, "container_path": nil, "item_path": nil, "container_cardinality": map[string]any{"status": "not_applicable", "minimum": nil, "maximum": nil, "source_refs": []any{}}, "source_refs": []any{}},
			"provider_result_codes": codeFact, "source_refs": []any{},
		})
		bases := func() map[string]any {
			return map[string]any{"path": map[string]any{"kind": "json_pointer", "value": "#/" + name}, "predicate": "present"}
		}
		selector := func(d map[string]any) map[string]any {
			return map[string]any{"accepted_http_status_codes": []int{200}, "root_kind": "object", "discriminators": []any{d}}
		}
		branches = append(branches, map[string]any{"branch_id": id, "classification": id, "selector": selector(bases()), "empty_result_semantics": "not_applicable", "required_fields": []any{}, "provider_result_code_status": "documented", "provider_result_codes": map[string]any{"path": path, "value_type": "string", "basis": "documented_code_map", codeField: []any{text}}})
		profiles = append(profiles, map[string]any{"branch_id": id, "classification": id, "selector": selector(bases()), "empty_result_semantics": "not_applicable", "required_fields": []any{}, "code_mode": "source", "code_mode_rationale": "The operation document specifies exact values."})
	}
	return branches, profiles, sources
}

func fixtureSourceCodes(document map[string]any, index int) map[string]any {
	return document["response_contract"].(map[string]any)["success_branches"].([]map[string]any)[index]["provider_result_codes"].(map[string]any)
}

func (f *catalogAssertionFixture) rebindCodePath(t *testing.T, branchIndex int, pointer string) {
	t.Helper()
	path := map[string]any{"kind": "json_pointer", "value": pointer}
	fixtureSourceCodes(f.document, branchIndex)["path"] = path
	f.assertion["assertion"].(map[string]any)["branches"].([]map[string]any)[branchIndex]["provider_result_codes"].(map[string]any)["path"] = path
	f.rebindDocument(t)
}

func (f *catalogAssertionFixture) rebindDocument(t *testing.T) {
	t.Helper()
	docMeta := writeCatalogFixture(t, f.root, f.documentPath, f.document)
	f.assertion["document_evidence"] = fixtureArtifactRef(docMeta)
	body := f.assertion["assertion"].(map[string]any)
	branches, _ := body["branches"].([]map[string]any)
	for i, branch := range branches {
		base := fmt.Sprintf("#/response_contract/success_branches/%d", i)
		ref := func(pointer string) map[string]any { return fixtureEvidenceRef(docMeta, pointer, "operation_document") }
		branch["source_refs"] = []any{ref(base), ref(base + "/payload"), ref(base + "/schema_shape"), ref(base + "/root_shape")}
		branch["http_status_source_refs"] = []any{ref(base + "/http_status_code")}
		branch["provider_result_code_evidence_refs"] = []any{ref(base + "/provider_result_codes")}
		branch["provider_result_codes"].(map[string]any)["source_refs"] = branch["provider_result_code_evidence_refs"]
		branch["selector"].(map[string]any)["discriminators"].([]any)[0].(map[string]any)["source_refs"] = []any{ref(base + "/documented_fields")}
	}
	f.writeManifest(t)
}

func (f *catalogAssertionFixture) writeManifest(t *testing.T) {
	t.Helper()
	docMeta := writeCatalogFixture(t, f.root, f.documentPath, f.document)
	docMeta.Kind = "operation_document_evidence"
	assertionMeta := writeCatalogFixture(t, f.root, f.assertionPath, f.assertion)
	assertionMeta.Kind = "operation_response_assertion"
	artifacts := []releaseManifestArtifact{f.sourceMeta, f.operationMeta, f.policyMeta, docMeta, assertionMeta}
	f.manifest = map[string]any{"schema_version": "datapan.release-manifest.v1", "source_registry": f.sourceMeta.Path, "artifact_count": len(artifacts), "artifacts": artifacts}
	writeCatalogFixture(t, f.root, "manifest.json", f.manifest)
}

func fixtureArtifactRef(meta releaseManifestArtifact) healthOperationPlanArtifactRef {
	return healthOperationPlanArtifactRef{Path: meta.Path, SHA256: meta.SHA256, Bytes: meta.Bytes}
}

func fixtureEvidenceRef(meta releaseManifestArtifact, pointer, kind string) map[string]any {
	return map[string]any{"artifact_path": meta.Path, "sha256": meta.SHA256, "json_pointer": pointer, "evidence_kind": kind}
}

func writeCatalogFixture(t *testing.T, root, path string, value any) releaseManifestArtifact {
	t.Helper()
	data, ok := value.([]byte)
	if !ok {
		var err error
		data, err = json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
	}
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0600); err != nil {
		t.Fatal(err)
	}
	return releaseManifestArtifact{Path: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Bytes: int64(len(data))}
}

func catalogFixturePayload(body string, includeMarker bool) string {
	if !includeMarker {
		return body
	}
	return strings.TrimSuffix(body, "}") + `,"resultMsg":"body-marker local-fixture-key"}`
}

func (f *catalogAssertionFixture) rebindSuccessCode(t *testing.T, valueType string, value any, example bool) {
	t.Helper()
	fact := fixtureSourceCodes(f.document, 0)
	branch := f.assertion["assertion"].(map[string]any)["branches"].([]map[string]any)[0]
	codes := branch["provider_result_codes"].(map[string]any)
	fact["value_type"], codes["value_type"] = valueType, valueType
	factValues := fact["success_values"].(map[string]any)
	factValues["values"], codes["success_values"] = []any{value}, []any{value}
	if example {
		fact["status"], fact["evidence_strength"], factValues["status"] = "example_only", "official_success_example", "example_only"
		branch["provider_result_code_status"], codes["basis"] = "expected_success_example", "official_success_example"
	}
	f.rebindDocument(t)
}

func TestCatalogVerifyRejectsLegacyEndpointAliasWithoutDeclaration(t *testing.T) {
	root := t.TempDir()
	const endpoint = "https://apis.data.go.kr/6300000/openapi2022/restrnt/getrestrnt"
	const body = `{"response":{"header":{"resultCode":"C00","resultMsg":"NORMAL SERVICE"},"body":{"items":[{"private":"body-marker"}]}}}`
	writeCatalogFixture(t, root, "standalone.json", []byte(`[{"id":"100","title":"Fixture provider","provider":"data.go.kr","priority":"P2","operations":[{"name":"List records","endpoint":"`+endpoint+`","request_params":[{"name":"serviceKey"}]}]}]`))
	f := &catalogAssertionFixture{root: root, registry: filepath.Join(root, "standalone.json")}
	result := runCatalogAssertionFixture(t, f, body, http.StatusOK)
	if result.Status != "failed" || result.SemanticStatus != "provider_error" {
		t.Fatalf("catalog verify accepted an undeclared endpoint compatibility code: %+v", result)
	}
	// The pre-existing ordinary-call/Health compatibility rule itself remains intact.
	if ok, _, _, _ := datago.ClassifyEndpointResponse(endpoint, http.StatusOK, "application/json", []byte(body)); !ok {
		t.Fatal("legacy endpoint classifier changed for its existing consumers")
	}
}
