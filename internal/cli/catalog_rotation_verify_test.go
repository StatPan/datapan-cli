package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/StatPan/datapan-cli/internal/datago"
)

const rotationTestValue = "synthetic &+%<값>"

var rotationTestParams = map[string]string{"cond[BASE_DATE::EQ]": rotationTestValue, "area_cd": "8765432"}

func rotationTestDigest(s string) string { return strings.Repeat(s, 64) }

type rotationFixture struct {
	root, shard, registry, plan, report, receipt string
	wire, batch, projected                       map[string]any
	env                                          fakeEnv
}

func newRotationFixture(t *testing.T) *rotationFixture {
	t.Helper()
	f := &rotationFixture{root: filepath.Join(t.TempDir(), "registry"), env: fakeEnv{
		"GITHUB_RUN_ID": "123456789", "GITHUB_RUN_ATTEMPT": "2", "SHARD_INDEX": "1",
		"GITHUB_SHA": "6501e664652512b6b49db8c3a356671fc77df074", "DATAPAN_DATA_GO_KR_KEY": catalogFixtureSecret,
	}}
	f.shard = filepath.Join(f.root, ".datapan", "runtime-freshness", "shard-1")
	f.registry = filepath.Join(f.shard, "registry.json")
	output := t.TempDir()
	f.plan, f.report, f.receipt = filepath.Join(output, "plan.json"), filepath.Join(output, "verification.json"), filepath.Join(output, "receipt.json")
	operation := func(name, seq string, params []any) map[string]any {
		return map[string]any{"name": name, "endpoint": catalogFixtureEndpoint + seq,
			"request_params": params, "source": map[string]any{"system": catalogDataGoProvider, "raw": map[string]any{
				"operation_seq": seq, "is_confirmed_for_dev_nm": "자동승인", "is_confirmed_for_prod_nm": "자동승인",
			}}}
	}
	auth := map[string]any{"name": "serviceKey", "location": "query", "auth": true}
	date := map[string]any{"name": "cond[BASE_DATE::EQ]", "location": "query", "schema": map[string]string{"type": "string"}}
	area := map[string]any{"name": "area_cd"}
	f.projected = map[string]any{"id": "100", "title": "Fixture", "provider": catalogDataGoProvider, "priority": "P2",
		"operations": []map[string]any{operation("history", "10", []any{auth, date, area}), operation("current", "11", []any{auth})}}
	f.writeProjection(t)
	source := writeCatalogFixture(t, f.root, healthOperationPlanSourceRegistryPath, []any{f.projected})
	source.Kind = "registry"
	manifestOp := func(seq, id, name string) map[string]any {
		return map[string]any{"operation_id": id, "protocol": "REST", "provenance": map[string]any{"provider": catalogDataGoProvider,
			"source_system": catalogDataGoProvider, "dataset_id": "100", "operation_name": name, "upstream_operation_key": seq},
			"transport": map[string]any{"endpoint": catalogFixtureEndpoint + seq, "method": "GET"}}
	}
	manifest := writeCatalogFixture(t, f.root, catalogOperationManifestPath, map[string]any{"schema_version": "datapan.data-go-kr-operation-manifest.v1",
		"source_snapshot": fixtureArtifactRef(source), "operations": []any{manifestOp("10", rotationTestDigest("1"), "history"), manifestOp("11", rotationTestDigest("2"), "current")}})
	manifest.Kind = "data_go_kr_operation_manifest"
	writeCatalogFixture(t, f.root, "manifest.json", map[string]any{"schema_version": "datapan.release-manifest.v1", "source_registry": source.Path,
		"artifact_count": 2, "artifacts": []releaseManifestArtifact{source, manifest}})
	batchOp := func(name, seq string) map[string]any {
		return map[string]any{"identity_key": "data_go_kr:100:" + seq, "dataset_id": "100", "operation": name, "operation_seq": seq,
			"contract_binding": map[string]any{"schema_version": "datapan.runtime-freshness-plan-contract-binding.v1", "identity_key": "data_go_kr:100:" + seq,
				"source_id": catalogDataGoSource, "dataset_id": "100", "operation_key": seq, "upstream_api_id": "100", "source_snapshot_sha256": source.SHA256,
				"operation_manifest_sha256": manifest.SHA256, "source_identity_sha256": rotationTestDigest("a"), "method_action_sha256": rotationTestDigest("b"),
				"parameter_contract_sha256": rotationTestDigest("c"), "contract_sha256": rotationTestDigest("d")}}
	}
	f.batch = map[string]any{"schema_version": "datapan.runtime-freshness-batch.v1", "registry": source.Path,
		"registry_snapshot": map[string]any{"source_sha256": source.SHA256, "operation_manifest_sha256": manifest.SHA256},
		"selection":         map[string]any{"shard_index": 1, "shard_count": 2, "selected_operations": 2, "batch_size": 2},
		"operations":        []map[string]any{batchOp("current", "11"), batchOp("history", "10")}}
	f.writeBatch(t)
	f.wire = map[string]any{"schema_version": rotationPlanVersion,
		"context": map[string]any{"run_id": f.env["GITHUB_RUN_ID"], "run_attempt": "2", "shard_index": 1, "registry_main_sha": f.env["GITHUB_SHA"]},
		"operations": []map[string]any{
			{"op_id": rotationTestDigest("2"), "binding_kind": "legacy", "default_params": map[string]string{}, "evidence_refs": []string{}},
			{"op_id": rotationTestDigest("1"), "binding_kind": "derived", "default_params": map[string]string{"cond[BASE_DATE::EQ]": rotationTestValue, "area_cd": "8765432"}, "evidence_refs": []string{rotationTestDigest("e"), rotationTestDigest("f")}},
		}}
	f.writePlan(t)
	return f
}

func (f *rotationFixture) writeBatch(t *testing.T) {
	t.Helper()
	f.env[rotationBatchDigestEnv] = writeCatalogFixture(t, f.shard, catalogBatchName, f.batch).SHA256
}
func (f *rotationFixture) writeProjection(t *testing.T) {
	t.Helper()
	writeCatalogFixture(t, f.shard, "registry.json", []any{f.projected})
}
func (f *rotationFixture) writePlan(t *testing.T) {
	t.Helper()
	delete(f.wire, "plan_digest")
	digest := catalogScopeSHA(catalogScopeJSON(f.wire))
	f.env[rotationDigestEnv], f.wire["plan_digest"] = digest, digest
	writeCatalogFixture(t, filepath.Dir(f.plan), filepath.Base(f.plan), f.wire)
}
func (f *rotationFixture) args() []string {
	return []string{"catalog", "verify", "--registry", f.registry, "--rotation-plan", f.plan, "--rotation-receipt", f.receipt, "--output", f.report, "--limit=2", "--json"}
}

func TestCatalogRotationMixedReportAndReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, firstStatus, secondStatus string
		firstErr                        error
		firstCode, expectedCalls        int
	}{
		{"both-dispatched", "verified", "verified", nil, 200, 2},
		{"dispatch-error", "failed", "verified", errors.New("transport echoed " + rotationTestValue + " " + catalogFixtureSecret), 0, 2},
		{"quota-stop", "failed", "skipped", nil, 429, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRotationFixture(t)
			before := rotationFixtureBytes(t, f)
			calls := 0
			client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				q := req.URL.Query()
				if req.Method != "GET" || req.URL.Host != "apis.data.go.kr" || q.Get("serviceKey") != catalogFixtureSecret {
					t.Fatal("incorrect canonical transport or auth")
				}
				if calls == 1 {
					for key, value := range rotationTestParams {
						if !slices.Equal(q[key], []string{value}) {
							t.Fatal("decoded query differs from the exact derived subset")
						}
					}
					if req.URL.Path != "/100/list10" {
						t.Fatal("plan order was confused with projection order")
					}
					if tc.firstErr != nil {
						return nil, tc.firstErr
					}
				} else if req.URL.Path != "/100/list11" || q.Has("area_cd") || q.Has("cond[BASE_DATE::EQ]") {
					t.Fatal("derived values crossed into a legacy row")
				}
				status := 200
				if calls == 1 {
					status = tc.firstCode
				}
				body := fmt.Sprintf(`{"response":{"header":{"resultCode":"00","resultMsg":%q}}}`, rotationTestValue+" "+catalogFixtureSecret)
				headers := http.Header{"Content-Type": {"application/json"}}
				if status == 429 {
					headers.Set("Retry-After", "8765432")
				}
				return &http.Response{Request: req, StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			code, stdout, stderr := runTest(f.args(), f.env, client)
			report, receipt, data := readRotationFixtureResult(t, f)
			rawReceipt, _ := os.ReadFile(f.receipt)
			rotationAssertRedacted(t, stdout+stderr+string(data)+string(rawReceipt))
			if calls != tc.expectedCalls || report.Politeness.Attempts != calls || report.Results[0].Status != tc.firstStatus || report.Results[1].Status != tc.secondStatus || (code == exitOK) != (tc.firstStatus == "verified") {
				t.Fatalf("dispatch summary mismatch: calls=%d exit=%d report=%+v", calls, code, report)
			}
			if receipt.Results[0].OpID != rotationTestDigest("1") || receipt.Results[0].UsedParamsDigest != catalogScopeSHA(catalogScopeJSON(rotationTestParams)) ||
				receipt.Results[1].OpID != rotationTestDigest("2") || receipt.Results[1].Dispatched != (calls == 2) {
				t.Fatalf("receipt is misbound: %+v", receipt)
			}
			if calls == 2 && receipt.Results[1].UsedParamsDigest != "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a" {
				t.Fatal("dispatched legacy row must attest the empty overlay")
			}
			for path, want := range before {
				if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
					t.Fatal("rotation mutated input files")
				}
			}
		})
	}
}

func readRotationFixtureResult(t *testing.T, f *rotationFixture) (datago.VerificationReport, rotationReceipt, []byte) {
	t.Helper()
	var report datago.VerificationReport
	var receipt rotationReceipt
	data, err := os.ReadFile(f.report)
	if err != nil || json.Unmarshal(data, &report) != nil {
		t.Fatalf("report unavailable: %v", err)
	}
	validateSchemaBytesForTest(t, compileRepositorySchemaForTest(t, "datapan.verification.v1.schema.json"), data)
	raw, err := os.ReadFile(f.receipt)
	if err != nil || json.Unmarshal(raw, &receipt) != nil || receipt.Schema != rotationReceiptVersion || receipt.VerificationSHA != catalogScopeSHA(data) ||
		receipt.PlanDigest != f.env[rotationDigestEnv] || len(report.Results) != 2 || len(receipt.Results) != 2 {
		t.Fatalf("receipt/report linkage invalid: %v", err)
	}
	for i, row := range receipt.Results {
		if row.ResultIndex != i || row.PlanDigest != receipt.PlanDigest || row.EvidenceRefs == nil || row.Dispatched != (row.UsedParamsDigest != "") ||
			report.Results[i].ContractBinding != nil || report.Results[i].URL != "" || report.Results[i].Params != nil {
			t.Fatalf("unsafe or misindexed row %d: %+v", i, row)
		}
	}
	return report, receipt, data
}

func rotationFixtureBytes(t *testing.T, f *rotationFixture) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte)
	for _, path := range []string{f.registry, f.plan, filepath.Join(f.shard, catalogBatchName), filepath.Join(f.root, "manifest.json"),
		filepath.Join(f.root, healthOperationPlanSourceRegistryPath), filepath.Join(f.root, catalogOperationManifestPath)} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out[path] = data
	}
	return out
}

func rotationAssertRedacted(t *testing.T, output string) {
	t.Helper()
	for _, private := range []string{catalogFixtureSecret, rotationTestValue, "8765432", url.QueryEscape(rotationTestValue), "serviceKey=", "apis.data.go.kr/100/"} {
		if strings.Contains(output, private) {
			t.Fatal("rotation output exposed a synthetic input or request URL")
		}
	}
}

func TestCatalogRotationRejectedBeforeAuth(t *testing.T) {
	cases := []struct {
		name, reason string
		change       func(*testing.T, *rotationFixture, []string) []string
	}{
		{"only-digest", errRotationProofMissing.Error(), func(_ *testing.T, _ *rotationFixture, a []string) []string { return append(a[:4], a[8:]...) }},
		{"only-receipt-flag", errRotationProofMissing.Error(), func(_ *testing.T, f *rotationFixture, a []string) []string {
			delete(f.env, rotationDigestEnv)
			delete(f.env, rotationBatchDigestEnv)
			return append(a[:4], a[6:]...)
		}},
		{"only-plan-flag", errRotationProofMissing.Error(), func(_ *testing.T, f *rotationFixture, a []string) []string {
			delete(f.env, rotationDigestEnv)
			return append(a[:6], a[8:]...)
		}},
		{"empty-indicator", errRotationProofMissing.Error(), func(_ *testing.T, f *rotationFixture, a []string) []string { f.env[rotationDigestEnv] = ""; return a }},
		{"missing-plan", errRotationProofMissing.Error(), func(t *testing.T, f *rotationFixture, a []string) []string {
			if err := os.Remove(f.plan); err != nil {
				t.Fatal(err)
			}
			return a
		}},
		{"missing-digest", errRotationProofMissing.Error(), func(_ *testing.T, f *rotationFixture, a []string) []string {
			delete(f.env, rotationDigestEnv)
			return a
		}},
		{"invalid-digest", errRotationProofInvalid.Error(), func(_ *testing.T, f *rotationFixture, a []string) []string {
			f.env[rotationDigestEnv] = strings.Repeat("A", 64)
			return a
		}},
		{"untrusted-local-digest", errRotationProofInvalid.Error(), func(_ *testing.T, f *rotationFixture, a []string) []string {
			f.env[rotationDigestEnv] = rotationTestDigest("0")
			return a
		}},
		{"current-run-mismatch", errRotationContext.Error(), func(_ *testing.T, f *rotationFixture, a []string) []string {
			f.env["GITHUB_RUN_ID"] = "99999"
			return a
		}},
		{"current-attempt-mismatch", errRotationContext.Error(), func(_ *testing.T, f *rotationFixture, a []string) []string {
			f.env["GITHUB_RUN_ATTEMPT"] = "3"
			return a
		}},
		{"current-sha-mismatch", errRotationContext.Error(), func(_ *testing.T, f *rotationFixture, a []string) []string {
			f.env["GITHUB_SHA"] = strings.Repeat("a", 40)
			return a
		}},
		{"cross-shard", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture, a []string) []string {
			f.env["SHARD_INDEX"] = "0"
			f.wire["context"].(map[string]any)["shard_index"] = 0
			f.writePlan(t)
			return a
		}},
		{"moved-shard", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture, a []string) []string {
			f.batch["selection"].(map[string]any)["shard_index"] = 0
			f.writeBatch(t)
			return a
		}},
		{"batch-snapshot", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture, a []string) []string {
			f.batch["registry_snapshot"].(map[string]any)["source_sha256"] = rotationTestDigest("0")
			f.writeBatch(t)
			return a
		}},
		{"plan-order", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture, a []string) []string {
			slices.Reverse(f.wire["operations"].([]map[string]any))
			f.writePlan(t)
			return a
		}},
		{"unmodeled-projection-drift", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture, a []string) []string {
			f.projected["operations"].([]map[string]any)[0]["request_params"].([]any)[1].(map[string]any)["schema"] = map[string]string{"type": "integer"}
			f.writeProjection(t)
			return a
		}},
		{"projected-default-drift", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture, a []string) []string {
			f.projected["operations"].([]map[string]any)[0]["default_params"] = rotationTestParams
			f.writeProjection(t)
			return a
		}},
		{"query-auth-alias", rotationParamsRejected, func(t *testing.T, f *rotationFixture, a []string) []string {
			f.wire["operations"].([]map[string]any)[1]["default_params"].(map[string]string)["Service_Key"] = rotationTestValue
			f.writePlan(t)
			return a
		}},
		{"legacy-flags", "rotation_options_invalid", func(_ *testing.T, _ *rotationFixture, a []string) []string { return append(a, "--ref", "100") }},
		{"cross-output", "rotation_output_unavailable", func(_ *testing.T, f *rotationFixture, a []string) []string { a[7] = f.report; return a }},
		{"clobber-projection", "rotation_output_unavailable", func(_ *testing.T, f *rotationFixture, a []string) []string { a[9] = f.registry; return a }},
		{"canon-new-file", "rotation_output_unavailable", func(_ *testing.T, f *rotationFixture, a []string) []string {
			a[9] = filepath.Join(f.root, "new.json")
			return a
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRotationFixture(t)
			args := tc.change(t, f, f.args())
			env := healthStaticTestEnv(func(key string) (string, bool) {
				if slices.Contains(datago.KeyEnvNames, key) {
					t.Fatal("rejected rotation reached credential lookup")
				}
				return f.env.LookupEnv(key)
			})
			var stdout, stderr bytes.Buffer
			code := Run(args, &stdout, &stderr, env, roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("rejected rotation reached transport")
				return nil, nil
			}))
			out := stdout.String() + stderr.String()
			if code == exitOK || !strings.Contains(out, tc.reason) || strings.Contains(out, `"ok": true`) {
				t.Fatalf("unexpected rejection: %d %s", code, out)
			}
			rotationAssertRedacted(t, out)
			for _, path := range []string{f.receipt, f.report} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("rejected invocation wrote output")
				}
			}
		})
	}
}

func TestCatalogRotationIncompleteOverlaySkipsBeforeAuth(t *testing.T) {
	f := newRotationFixture(t)
	// Put derived last, so the legacy row may use its regular credential path.
	projected := f.projected["operations"].([]map[string]any)
	slices.Reverse(projected)
	f.writeProjection(t)
	delete(f.wire["operations"].([]map[string]any)[1]["default_params"].(map[string]string), "area_cd")
	f.writePlan(t)
	calls := 0
	code, _, _ := runTest(f.args(), f.env, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path != "/100/list11" {
			t.Fatal("incomplete overlay dispatched")
		}
		return &http.Response{StatusCode: 200, Request: req, Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{"Content-Type": {"application/json"}}}, nil
	}))
	report, receipt, _ := readRotationFixtureResult(t, f)
	if code == exitOK || calls != 1 || report.Results[1].Status != "skipped" || report.Results[1].Reason != rotationParamsMissing || receipt.Results[1].Dispatched {
		t.Fatalf("incomplete input did not skip: %+v", report.Results)
	}
}

func TestCatalogRotationDispatchChecksDecodedMultiplicity(t *testing.T) {
	const target = "https://apis.data.go.kr/100/list"
	good := url.Values{"q": {"a+&%"}, "serviceKey": {catalogFixtureSecret}}
	for _, tc := range []struct {
		name, method, endpoint, query string
		accepted                      bool
	}{
		{"exact", "GET", target, good.Encode(), true},
		{"missing", "GET", target, "serviceKey=fixture", false},
		{"duplicate", "GET", target, good.Encode() + "&%71=a%2B%26%25", false},
		{"decode-once", "GET", target, "q=a%252B%2526%2525", false},
		{"malformed", "GET", target, good.Encode() + "&other=%GG", false},
		{"wrong-path", "GET", target + "2", good.Encode(), false},
		{"wrong-method", "POST", target, good.Encode(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guard := &rotationDispatch{endpoint: target, overlay: map[string]string{"q": "a+&%"}}
			called := 0
			pacer := newVerificationPacer(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				called++
				return &http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			}), liveVerificationClock())
			paced := &verificationPacedCandidate{pacer: pacer, beforeDispatch: guard.validate}
			req, err := http.NewRequest(tc.method, tc.endpoint+"?"+tc.query, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := paced.Do(req)
			closeVerificationResponse(resp)
			if (err == nil) != tc.accepted || (called == 1) != tc.accepted || guard.mismatch == tc.accepted || (guard.usedDigest != "") != tc.accepted {
				t.Fatalf("unexpected outbound decision: accepted=%v calls=%d", err == nil, called)
			}
		})
	}
}

func TestCatalogRotationLegacyWithoutIndicators(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "registry.json")
	writeCatalogFixture(t, root, "registry.json", []byte(`[{"id":"10","title":"legacy","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://apis.data.go.kr/legacy"}]}]`))
	calls := 0
	code, stdout, _ := runTest([]string{"catalog", "verify", "--registry", path, "--json"}, fakeEnv{"GITHUB_RUN_ID": "123", "DATAPAN_DATA_GO_KR_KEY": catalogFixtureSecret}, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Request: req, Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{"Content-Type": {"application/json"}}}, nil
	}))
	if code != exitOK || calls != 1 || !strings.Contains(stdout, `"status": "verified"`) {
		t.Fatalf("non-rotation CLI regressed: %d, %d", code, calls)
	}
}

// Rebuild the synthetic release and trusted batch anchors around a test
// mutation. This makes decoder/transport tests independent of hash failure.
func (f *rotationFixture) rebindArtifacts(t *testing.T, changeManifest func([]byte) []byte) {
	t.Helper()
	f.writeProjection(t)
	source := writeCatalogFixture(t, f.root, healthOperationPlanSourceRegistryPath, []any{f.projected})
	source.Kind = "registry"
	manifestBytes, err := os.ReadFile(filepath.Join(f.root, catalogOperationManifestPath))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Schema     string                     `json:"schema_version"`
		Snapshot   releaseManifestArtifact    `json:"source_snapshot"`
		Operations []catalogManifestOperation `json:"operations"`
	}
	if err := json.Unmarshal(manifestBytes, &document); err != nil {
		t.Fatal(err)
	}
	document.Snapshot = source
	projected := f.projected["operations"].([]map[string]any)
	for i := range document.Operations {
		document.Operations[i].Transport.Endpoint = projected[i]["endpoint"].(string)
	}
	manifestBytes, err = json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if changeManifest != nil {
		manifestBytes = changeManifest(manifestBytes)
	}
	manifest := writeCatalogFixture(t, f.root, catalogOperationManifestPath, manifestBytes)
	manifest.Kind = "data_go_kr_operation_manifest"
	writeCatalogFixture(t, f.root, "manifest.json", map[string]any{"schema_version": "datapan.release-manifest.v1", "source_registry": source.Path,
		"artifact_count": 2, "artifacts": []releaseManifestArtifact{source, manifest}})
	f.batch["registry_snapshot"] = map[string]string{"source_sha256": source.SHA256, "operation_manifest_sha256": manifest.SHA256}
	for _, op := range f.batch["operations"].([]map[string]any) {
		binding := op["contract_binding"].(map[string]any)
		binding["source_snapshot_sha256"], binding["operation_manifest_sha256"] = source.SHA256, manifest.SHA256
	}
	f.writeBatch(t)
}

func TestCatalogRotationBatchAnchorAndStrictManifest(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		alter        func(*testing.T, *rotationFixture)
	}{
		{"batch-missing", errRotationProofMissing.Error(), func(_ *testing.T, f *rotationFixture) { delete(f.env, rotationBatchDigestEnv) }},
		{"batch-empty", errRotationProofMissing.Error(), func(_ *testing.T, f *rotationFixture) { f.env[rotationBatchDigestEnv] = "" }},
		{"batch-invalid", errRotationProofInvalid.Error(), func(_ *testing.T, f *rotationFixture) { f.env[rotationBatchDigestEnv] = strings.Repeat("A", 64) }},
		{"batch-param-contract-swapped", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture) {
			row := f.batch["operations"].([]map[string]any)[1]["contract_binding"].(map[string]any)
			row["parameter_contract_sha256"] = rotationTestDigest("e")
			writeCatalogFixture(t, f.shard, catalogBatchName, f.batch) // Keep the independent anchor.
		}},
		{"batch-upstream-api-swapped", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture) {
			row := f.batch["operations"].([]map[string]any)[1]["contract_binding"].(map[string]any)
			row["upstream_api_id"] = "other-canonical-operation"
			writeCatalogFixture(t, f.shard, catalogBatchName, f.batch)
		}},
		{"batch-exact-bytes", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture) {
			data, err := os.ReadFile(filepath.Join(f.shard, catalogBatchName))
			if err != nil {
				t.Fatal(err)
			}
			writeCatalogFixture(t, f.shard, catalogBatchName, append(data, '\n'))
		}},
		{"manifest-duplicate", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture) {
			f.rebindArtifacts(t, func(data []byte) []byte {
				return bytes.Replace(data, []byte(`"protocol":"REST"`), []byte(`"protocol":"SOAP","protocol":"REST"`), 1)
			})
		}},
		{"manifest-invalid-utf8", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture) {
			f.rebindArtifacts(t, func(data []byte) []byte {
				return bytes.Replace(data, []byte(`"protocol":"REST"`), []byte("\"additional\":\"\xff\",\"protocol\":\"REST\""), 1)
			})
		}},
		{"manifest-unpaired-surrogate", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture) {
			f.rebindArtifacts(t, func(data []byte) []byte {
				return bytes.Replace(data, []byte(`"protocol":"REST"`), []byte(`"additional":"\uD800","protocol":"REST"`), 1)
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRotationFixture(t)
			tc.alter(t, f)
			assertRotationNoAuth(t, f, f.args(), tc.reason)
		})
	}
	t.Run("batch-env-only", func(t *testing.T) {
		f := newRotationFixture(t)
		delete(f.env, rotationDigestEnv)
		assertRotationNoAuth(t, f, []string{"catalog", "verify", "--registry", f.registry, "--json"}, errRotationProofMissing.Error())
	})
}

func assertRotationNoAuth(t *testing.T, f *rotationFixture, args []string, reason string) {
	t.Helper()
	var out, stderr bytes.Buffer
	env := healthStaticTestEnv(func(key string) (string, bool) {
		if slices.Contains(datago.KeyEnvNames, key) {
			t.Fatal("rotation reached credential lookup")
		}
		return f.env.LookupEnv(key)
	})
	code := Run(args, &out, &stderr, env, roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("rotation reached provider client")
		return nil, nil
	}))
	var doc struct {
		OK      bool
		Error   string
		Skipped []struct {
			Index          int `json:"result_index"`
			Status, Reason string
		} `json:"skipped_results"`
	}
	if json.Unmarshal(out.Bytes(), &doc) != nil || code == exitOK || doc.OK || doc.Error != reason || len(doc.Skipped) != 2 {
		t.Fatalf("expected indexed rejection diagnostics: %d %s %s", code, out.String(), stderr.String())
	}
	for i, row := range doc.Skipped {
		if row.Index != i || row.Status != "skipped" || row.Reason != reason {
			t.Fatalf("incorrect skip row: %+v", row)
		}
	}
	for _, file := range []string{f.report, f.receipt} {
		if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("rejected rotation wrote evidence")
		}
	}
}

func TestCatalogRotationAllSkippedFails(t *testing.T) {
	for _, mode := range []string{"plaintext-and-approval-unknown", "requiredness-proof-unavailable"} {
		t.Run(mode, func(t *testing.T) {
			f := newRotationFixture(t)
			ops := f.projected["operations"].([]map[string]any)
			want := []string{catalogRequirednessUnavailable, catalogRequirednessUnavailable}
			if mode == "plaintext-and-approval-unknown" {
				ops[1]["endpoint"] = strings.Replace(ops[1]["endpoint"].(string), "https:", "http:", 1)
				delete(ops[0]["source"].(map[string]any)["raw"].(map[string]any), "is_confirmed_for_dev_nm")
				want = []string{rotationApprovalUnproven, rotationTransportUnsupported}
			} else {
				for _, op := range ops {
					op["request_params"].([]any)[0].(map[string]any)["required"] = true
				}
			}
			f.rebindArtifacts(t, nil)
			var out, stderr bytes.Buffer
			env := healthStaticTestEnv(func(key string) (string, bool) {
				if slices.Contains(datago.KeyEnvNames, key) {
					t.Fatal("blocked row reached credentials")
				}
				return f.env.LookupEnv(key)
			})
			code := Run(f.args(), &out, &stderr, env, roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("blocked row reached transport")
				return nil, nil
			}))
			report, receipt, _ := readRotationFixtureResult(t, f)
			if code == exitOK || strings.Contains(out.String(), `"ok": true`) {
				t.Fatal("all-skipped rotation claimed success")
			}
			for i, row := range report.Results {
				if row.Status != "skipped" || row.Reason != want[i] || receipt.Results[i].Dispatched {
					t.Fatalf("incorrect skipped result: %+v", row)
				}
			}
		})
	}
}
