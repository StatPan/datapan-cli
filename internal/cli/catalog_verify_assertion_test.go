package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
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
	registryFromEnv                        bool
	assertion, batch, document, manifest   map[string]any
	policy                                 map[string]any
	assertionPath, documentPath, batchPath string
	sourceMeta, operationMeta, policyMeta  releaseManifestArtifact
}

func TestCatalogVerifyDeclaredProviderCodes(t *testing.T) {
	tests := []struct {
		name, body, reason string
		status             int
		alternateOperation bool
		omitBodyMarker     bool
		change             func(*testing.T, *catalogAssertionFixture)
	}{
		{name: "documented string", body: `{"ok":true,"resultCode":"PASS"}`},
		{name: "documented integer", body: `{"ok":true,"resultCode":200}`, change: func(t *testing.T, f *catalogAssertionFixture) { f.rebindSuccessCode(t, "integer", 200, false) }},
		{name: "integer not coerced from string", body: `{"ok":true,"resultCode":"200"}`, reason: "response_provider_code_unknown", change: func(t *testing.T, f *catalogAssertionFixture) { f.rebindSuccessCode(t, "integer", 200, false) }},
		{name: "official success example", body: `{"ok":true,"resultCode":"C00","records":[]}`, change: func(t *testing.T, f *catalogAssertionFixture) { f.bindOfficialSuccessCollection(t) }},
		{name: "canonical explicit registry", body: `{"ok":true,"resultCode":"PASS"}`, change: func(_ *testing.T, f *catalogAssertionFixture) {
			f.registry = filepath.Join(f.root, healthOperationPlanSourceRegistryPath)
		}},
		{name: "canonical registry from env", body: `{"ok":true,"resultCode":"PASS"}`, change: func(_ *testing.T, f *catalogAssertionFixture) {
			f.registry = filepath.Join(f.root, healthOperationPlanSourceRegistryPath)
			f.registryFromEnv = true
		}},
		{name: "canonical registry from env rejects undeclared 00", omitBodyMarker: true, body: `{"ok":true,"resultCode":"00"}`, reason: "response_provider_code_unknown", change: func(_ *testing.T, f *catalogAssertionFixture) {
			f.registry = filepath.Join(f.root, healthOperationPlanSourceRegistryPath)
			f.registryFromEnv = true
		}},
		{name: "provider error", body: `{"err":true,"resultCode":"DENY"}`, reason: "response_provider_error"},
		{name: "error wins across competing selectors", body: `{"ok":true,"err":true,"resultCode":"PASS","errorCode":"DENY"}`, reason: "response_provider_error", change: func(t *testing.T, f *catalogAssertionFixture) {
			f.rebindCodePath(t, 1, "#/errorCode")
		}},
		{name: "deleted reviewed provider-error branch", body: `{"ok":true,"err":true,"resultCode":"PASS","errorCode":"DENY"}`, reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.rebindCodePath(t, 1, "#/errorCode")
			body := f.assertion["assertion"].(map[string]any)
			body["branches"] = f.assertionBranches()[:1]
			f.writeManifest(t)
		}},
		{name: "source HTTP status differs after digest refresh", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.sourceBranches()[0]["http_status_code"] = 201
			f.rebindDocument(t)
		}},
		{name: "source payload kind differs", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.sourceBranches()[0]["payload"].(map[string]any)["kind"] = "xml"
			f.rebindDocument(t)
		}},
		{name: "branches must use the same reviewed profile", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			rows := f.policy["profiles"].([]any)
			other := maps.Clone(rows[0].(map[string]any))
			other["profile_id"] = "another-catalog-profile"
			f.policy["profiles"] = append(rows, other)
			f.rebindPolicy(t)
			f.assertionBranches()[1]["review_refs"] = []any{fixtureEvidenceRef(f.policyMeta, "#/profiles/1/request/response/branches/1", "reviewed_policy")}
			f.writeManifest(t)
		}},
		{name: "source discriminator fact no longer proves selector", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			field := f.sourceBranches()[0]["documented_fields"].([]any)[0].(map[string]any)
			field["path"] = map[string]any{"kind": "json_pointer", "value": "#/anotherField"}
			f.rebindDocument(t)
		}},
		{name: "discriminator fact HTTP status differs", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.discriminatorFact(0)["http_status_code"] = 201
			f.rebindDocument(t)
		}},
		{name: "discriminator fact schema variant differs", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.discriminatorFact(0)["schema_variant"] = map[string]any{"kind": "oneOf", "index": 1}
			f.rebindDocument(t)
		}},
		{name: "discriminator fact has no source citation", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.discriminatorFact(0)["source_refs"] = []any{}
			f.rebindDocument(t)
		}},
		{name: "discriminator fact has a blank citation", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.discriminatorFact(0)["source_refs"] = []any{map[string]any{"evidence_kind": " ", "locator": map[string]any{"kind": "html_table_cell", "source_id": "operation_detail_html", "table_index": 0, "row_index": 0, "cell_index": 0}}}
			f.rebindDocument(t)
		}},
		{name: "success values have no source citation", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			fixtureSourceCodes(f.document, 0)["success_values"].(map[string]any)["source_refs"] = []any{}
			f.rebindDocument(t)
		}},
		{name: "error values have no source citation", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			fixtureSourceCodes(f.document, 1)["error_values"].(map[string]any)["source_refs"] = []any{}
			f.rebindDocument(t)
		}},
		{name: "official example values have no source citation", body: `{"ok":true,"resultCode":"C00","records":[]}`, reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.bindOfficialSuccessCollection(t)
			fixtureSourceCodes(f.document, 0)["success_values"].(map[string]any)["source_refs"] = []any{}
			f.rebindDocument(t)
		}},
		{name: "provider code fact has no source citation", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			fixtureSourceCodes(f.document, 0)["source_refs"] = []any{}
			f.rebindDocument(t)
		}},
		{name: "source discriminator refers to existing wrong branch fact", reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			d := f.assertionBranches()[0]["selector"].(map[string]any)["discriminators"].([]any)[0].(map[string]any)
			d["source_refs"].([]any)[0].(map[string]any)["json_pointer"] = "#/response_contract/success_branches/1/documented_fields/0"
			f.writeManifest(t)
		}},
		// An unscoped resultMsg is itself incomplete gateway status evidence.
		// Keep the redaction marker in ordinary data when testing missing bound codes.
		{name: "missing code", omitBodyMarker: true, body: `{"ok":true,"bodyMarker":"body-marker local-fixture-key"}`, reason: "response_provider_code_unknown"},
		{name: "wrong type", body: `{"ok":true,"resultCode":200}`, reason: "response_provider_code_unknown"},
		{name: "implicit 200 rejected", body: `{"ok":true,"resultCode":"200"}`, reason: "response_provider_code_unknown"},
		{name: "implicit C00 rejected", body: `{"ok":true,"resultCode":"C00"}`, reason: "response_provider_code_unknown"},
		{name: "implicit 0000 rejected", body: `{"ok":true,"resultCode":"0000"}`, reason: "response_provider_code_unknown"},
		{name: "implicit OK rejected", body: `{"ok":true,"resultCode":"OK"}`, reason: "response_provider_code_unknown"},
		{name: "implicit 00 rejected for bound assertion", body: `{"ok":true,"resultCode":"00"}`, reason: "response_provider_code_unknown"},
		{name: "wrong path", omitBodyMarker: true, body: `{"ok":true,"response":{"resultCode":"PASS"},"bodyMarker":"body-marker local-fixture-key"}`, reason: "response_provider_code_unknown"},
		{name: "wrong HTTP status", body: `{"ok":true,"resultCode":"PASS"}`, status: 503, reason: "response_status_not_accepted"},
		{name: "duplicate payload key", body: `{"ok":false,"ok":true,"resultCode":"PASS"}`, reason: "response_payload_invalid"},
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
		{name: "same Registry without a selected assertion", omitBodyMarker: true, body: `{"resultCode":"00"}`, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.removeAssertion(t)
		}},
		{name: "unasserted projected operation sequence swapped", omitBodyMarker: true, alternateOperation: true, body: `{"resultCode":"00"}`, reason: catalogBindingUnavailable, change: func(t *testing.T, f *catalogAssertionFixture) {
			f.removeAssertion(t)
			data, err := os.ReadFile(f.registry)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.registry, []byte(strings.Replace(string(data), `"operation_seq":10`, `"operation_seq":11`, 1)), 0600); err != nil {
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
			f := newCatalogAssertionFixture(t, tc.alternateOperation)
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
			result := runCatalogAssertionFixture(t, f, catalogFixturePayload(body, !tc.omitBodyMarker), status)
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
	args := []string{"catalog", "verify", "--output", output, "--json"}
	env := fakeEnv{"DATAPAN_DATA_GO_KR_KEY": catalogFixtureSecret}
	if f.registryFromEnv {
		env["DATAPAN_REGISTRY_PATH"] = f.registry
	} else {
		args = append(args, "--registry", f.registry)
	}
	code, stdout, stderr := runTest(args, env, client)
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

func newCatalogAssertionFixture(t *testing.T, includeAlternateOperation bool) *catalogAssertionFixture {
	t.Helper()
	f := &catalogAssertionFixture{root: t.TempDir(), batchPath: ".datapan/runtime-freshness/shard-0/batch-plan.json", assertionPath: healthOperationResponseAssertionArtifactPathPrefix + catalogFixtureID + ".json", documentPath: "reports/operation-document-evidence/v2/100-10.json"}
	f.registry = filepath.Join(f.root, ".datapan/runtime-freshness/shard-0/registry.json")
	operation := func(seq int) map[string]any {
		return map[string]any{"name": "List records", "endpoint": catalogFixtureEndpoint,
			"request_params": []any{map[string]any{"name": "serviceKey"}},
			"source":         map[string]any{"system": "data.go.kr", "raw": map[string]any{"operation_seq": seq}}}
	}
	spec := map[string]any{"id": "100", "title": "Fixture provider", "provider": "data.go.kr", "priority": "P2", "operations": []any{operation(10)}}
	writeCatalogFixture(t, f.root, ".datapan/runtime-freshness/shard-0/registry.json", []any{spec})
	manifestOperation := func(seq, id string) map[string]any {
		return map[string]any{"operation_id": id, "protocol": "REST",
			"provenance": map[string]any{"provider": "data.go.kr", "source_system": "data.go.kr", "dataset_id": "100", "operation_name": "List records", "upstream_operation_key": seq},
			"transport":  map[string]any{"endpoint": catalogFixtureEndpoint, "method": "GET"}}
	}
	manifestRows := []any{manifestOperation("10", catalogFixtureID)}
	if includeAlternateOperation {
		// Same name and endpoint, but a distinct upstream operation that has no assertion.
		spec["operations"] = append(spec["operations"].([]any), operation(11))
		manifestRows = append(manifestRows, manifestOperation("11", strings.Repeat("1", 64)))
	}
	f.sourceMeta = writeCatalogFixture(t, f.root, healthOperationPlanSourceRegistryPath, []any{spec})
	f.sourceMeta.Kind = "registry"
	f.operationMeta = writeCatalogFixture(t, f.root, catalogOperationManifestPath, map[string]any{
		"schema_version": "datapan.data-go-kr-operation-manifest.v1", "source_snapshot": fixtureArtifactRef(f.sourceMeta),
		"operations": manifestRows,
	})
	f.operationMeta.Kind = "data_go_kr_operation_manifest"
	batchDigest := map[string]any{"source_sha256": f.sourceMeta.SHA256, "operation_manifest_sha256": f.operationMeta.SHA256}
	f.batch = map[string]any{"schema_version": "datapan.runtime-freshness-batch.v1", "registry": f.sourceMeta.Path, "registry_snapshot": batchDigest, "operations": []map[string]any{{
		"identity_key": "data_go_kr:100:10", "dataset_id": "100", "operation": "List records", "operation_seq": "10", "contract_binding": map[string]any{"schema_version": "datapan.runtime-freshness-plan-contract-binding.v1", "identity_key": "data_go_kr:100:10", "source_id": "data_go_kr", "dataset_id": "100", "operation_key": "10", "source_snapshot_sha256": f.sourceMeta.SHA256, "operation_manifest_sha256": f.operationMeta.SHA256},
	}}}
	writeCatalogFixture(t, f.root, f.batchPath, f.batch)
	review := map[string]any{"review_ref": "https://example.test/review", "reviewed_by": "Fixture review", "rationale": "An offline, source-scoped assertion fixture."}
	branches, profiles, sourceBranches := catalogFixtureBranches()
	f.policy = map[string]any{"schema_version": "datapan.operation-observation-policy.v1", "artifact_kind": "operation_observation_policy_set", "policies": []any{}, "profiles": []any{map[string]any{
		"profile_id": "catalog-test", "review": review, "selector": map[string]any{"source_id": "data_go_kr", "provider": "data.go.kr", "protocol": "REST", "effect": "read_only", "method": "GET", "authentication": map[string]any{"requirement": "required", "mechanism": "service_key", "placement": "query", "parameter_name": "serviceKey"}}, "request": map[string]any{"parameter_strategies": []any{}, "omit_unmapped_optional_parameters": true, "limits": map[string]any{"request_budget": 1, "timeout_ms": 1000, "max_request_bytes": 4096, "max_response_bytes": 4096}, "response": map[string]any{"payload_kind": "json", "branches": profiles}},
	}}}
	f.policyMeta = writeCatalogFixture(t, f.root, healthOperationPolicyArtifactPath, f.policy)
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
	contract := f.document["response_contract"].(map[string]any)
	contract["success_branches"] = sourceBranches
	contract["payload"] = sourceBranches[0]["payload"]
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
		variant := map[string]any{"kind": "oneOf", "index": i}
		refs := []any{map[string]any{"evidence_kind": "document_cell", "locator": map[string]any{"kind": "html_table_cell", "source_id": "operation_detail_html", "table_index": 0, "row_index": i, "cell_index": 0}}}
		value := map[string]any{"status": "documented", "values": []any{text}, "source_refs": refs}
		noValue := map[string]any{"status": "not_applicable", "values": []any{}, "source_refs": []any{}}
		path := map[string]any{"kind": "json_pointer", "value": "#/resultCode"}
		codeFact := map[string]any{"status": "documented", "evidence_strength": "explicit_documentation", "path": path, "value_type": "string", "success_values": noValue, "error_values": noValue, "source_refs": refs}
		codeFact[codeField] = value
		sources = append(sources, map[string]any{
			"http_status_code": 200, "schema_variant": variant,
			"payload":           map[string]any{"status": "documented", "kind": "json", "media_types": []string{"application/json"}, "source_refs": refs},
			"schema_shape":      map[string]any{"status": "complete", "source_refs": refs},
			"schema_source":     map[string]any{"status": "documented", "json_pointer": "#/examples", "source_refs": []any{}},
			"root_shape":        map[string]any{"status": "documented", "kind": "object", "qname": nil, "source_refs": []any{}},
			"documented_fields": []any{map[string]any{"http_status_code": 200, "schema_variant": variant, "name": name, "status": "documented", "path": map[string]any{"kind": "json_pointer", "value": "#/" + name}, "value_type": "boolean", "cardinality": map[string]any{"status": "documented", "minimum": 1, "maximum": 1, "source_refs": refs}, "source_refs": refs}}, "required_fields": []any{}, "coded_result_field_inventory": map[string]any{"status": "complete", "candidates": []any{}, "source_refs": []any{}},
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

func (f *catalogAssertionFixture) rebindPolicy(t *testing.T) {
	t.Helper()
	f.policyMeta = writeCatalogFixture(t, f.root, healthOperationPolicyArtifactPath, f.policy)
	f.policyMeta.Kind = "operation_observation_policy"
	for i, branch := range f.assertionBranches() {
		branch["review_refs"] = []any{fixtureEvidenceRef(f.policyMeta, fmt.Sprintf("#/profiles/0/request/response/branches/%d", i), "reviewed_policy")}
	}
	f.writeManifest(t)
}

func (f *catalogAssertionFixture) bindOfficialSuccessCollection(t *testing.T) {
	t.Helper()
	// Exercise the real compile_profile_assertion shape: only the official
	// success branch, with a documented result collection and exact pointers.
	f.rebindSuccessCode(t, "string", "C00", true)
	branch := f.assertionBranches()[0]
	source := f.sourceBranches()[0]
	f.assertion["assertion"].(map[string]any)["branches"] = f.assertionBranches()[:1]
	f.document["response_contract"].(map[string]any)["success_branches"] = f.sourceBranches()[:1]
	response := f.policy["profiles"].([]any)[0].(map[string]any)["request"].(map[string]any)["response"].(map[string]any)
	profileBranch := response["branches"].([]map[string]any)[0]
	response["branches"] = response["branches"].([]map[string]any)[:1]
	paths := map[string]any{
		"path":           map[string]any{"kind": "json_pointer", "value": "#/records"},
		"container_path": map[string]any{"kind": "json_pointer", "value": "#"},
		"item_path":      nil,
	}
	refs := source["schema_shape"].(map[string]any)["source_refs"]
	source["result_collection"] = map[string]any{"status": "documented", "value_type": "array", "path": paths["path"], "container_path": paths["container_path"], "item_path": nil,
		"container_cardinality": map[string]any{"status": "not_applicable", "minimum": nil, "maximum": nil, "source_refs": []any{}}, "source_refs": refs}
	profileBranch["result_collection"] = paths
	profileBranch["empty_result_semantics"] = "valid"
	branch["empty_result_semantics"] = "valid"
	branch["result_collection"] = map[string]any{"path": paths["path"], "container_path": paths["container_path"], "item_path": nil, "value_type": "array", "semantics": "valid"}
	f.rebindPolicy(t)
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
		branch["source_refs"] = []any{ref(base), ref(base + "/payload"), ref(base + "/schema_shape"), ref(base + "/root_shape"), ref(base + "/documented_fields/0")}
		branch["http_status_source_refs"] = []any{ref(base + "/http_status_code")}
		branch["provider_result_code_evidence_refs"] = []any{ref(base + "/provider_result_codes")}
		branch["provider_result_codes"].(map[string]any)["source_refs"] = branch["provider_result_code_evidence_refs"]
		branch["selector"].(map[string]any)["discriminators"].([]any)[0].(map[string]any)["source_refs"] = []any{ref(base + "/documented_fields/0")}
		if collection, ok := branch["result_collection"].(map[string]any); ok {
			collection["source_refs"] = []any{ref(base + "/result_collection")}
			branch["source_refs"] = append(branch["source_refs"].([]any), ref(base+"/result_collection"))
		}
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

func (f *catalogAssertionFixture) assertionBranches() []map[string]any {
	return f.assertion["assertion"].(map[string]any)["branches"].([]map[string]any)
}

func (f *catalogAssertionFixture) sourceBranches() []map[string]any {
	return f.document["response_contract"].(map[string]any)["success_branches"].([]map[string]any)
}

func (f *catalogAssertionFixture) removeAssertion(t *testing.T) {
	t.Helper()
	f.manifest["artifacts"] = []releaseManifestArtifact{f.sourceMeta, f.operationMeta, f.policyMeta}
	f.manifest["artifact_count"] = 3
	writeCatalogFixture(t, f.root, "manifest.json", f.manifest)
	if err := os.Remove(filepath.Join(f.root, f.assertionPath)); err != nil {
		t.Fatal(err)
	}
}

func (f *catalogAssertionFixture) discriminatorFact(index int) map[string]any {
	return f.sourceBranches()[index]["documented_fields"].([]any)[0].(map[string]any)
}
