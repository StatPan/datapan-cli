package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/StatPan/datapan-cli/internal/datago"
)

const frozenRequiredness1010Path = "contracts/official-request-requiredness/frozen-6246.json"

type requiredness1010Fixture struct {
	Plan      string `json:"frozen_plan_sha256"`
	Registry  string `json:"base_registry_sha256"`
	Manifest  string `json:"base_manifest_sha256"`
	Snapshots []struct {
		SHA      string `json:"sha256"`
		Counts   map[string]int
		AllFalse int `json:"all_false_candidates"`
	}
	Rows []requiredness1010Row
}

type requiredness1010Row struct {
	Name     string
	Registry json.RawMessage
	Manifest json.RawMessage
	Coverage map[string]struct {
		Identity, Status string
		Slots            []string
	}
	Proof *struct {
		catalogRequirednessProof
		Source struct {
			OperationPointer string `json:"operation_pointer"`
		} `json:"source"`
	} `json:"proof"`
}

func readRequiredness1010(t *testing.T) requiredness1010Fixture {
	t.Helper()
	data, err := os.ReadFile("testdata/requiredness-1010/replay.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture requiredness1010Fixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, row := range fixture.Rows {
		names = append(names, row.Name)
	}
	if !slices.Equal(names, []string{"all_false_first", "mixed", "partial", "unresolved", "all_false_second"}) || len(fixture.Snapshots) != 3 {
		t.Fatal("incomplete replay fixture")
	}
	return fixture
}

func loadRequiredness1010(t *testing.T) []requiredness1010Row {
	t.Helper()
	return readRequiredness1010(t).Rows
}

// Only apply the captured booleans by exact name. In particular, the fixture
// projection retains no default, probe, sample or caller values.
func (r requiredness1010Row) registry(t *testing.T) json.RawMessage {
	t.Helper()
	if r.Proof == nil {
		return r.Registry
	}
	var row map[string]any
	if err := json.Unmarshal(r.Registry, &row); err != nil {
		t.Fatal(err)
	}
	apply1010Flags(t, row["operations"].([]any)[0].(map[string]any), r.Proof.catalogRequirednessProof)
	return catalogScopeJSON(row)
}

func (r requiredness1010Row) rotation(t *testing.T) *rotationFixture {
	t.Helper()
	f := &rotationFixture{root: t.TempDir(), env: fakeEnv{
		"GITHUB_RUN_ID": "1", "GITHUB_RUN_ATTEMPT": "1", "SHARD_INDEX": "0",
		"GITHUB_SHA": "2cf2fd7faea2220ebfd656d71a982eeefe7aa848",
	}}
	f.shard = filepath.Join(f.root, ".datapan", "runtime-freshness", "shard-0") // Test-owned, not user data.
	f.registry = filepath.Join(f.shard, "registry.json")
	out := t.TempDir()
	f.plan, f.report, f.receipt = filepath.Join(out, "plan.json"), filepath.Join(out, "report.json"), filepath.Join(out, "receipt.json")
	registry := []json.RawMessage{r.registry(t)}
	writeCatalogFixture(t, f.shard, "registry.json", registry)
	source := writeCatalogFixture(t, f.root, healthOperationPlanSourceRegistryPath, registry)
	source.Kind = "registry"
	manifest := writeCatalogFixture(t, f.root, catalogOperationManifestPath, map[string]any{
		"schema_version": "datapan.data-go-kr-operation-manifest.v1", "source_snapshot": fixtureArtifactRef(source),
		"operations": []json.RawMessage{r.Manifest},
	})
	manifest.Kind = "data_go_kr_operation_manifest"
	proof := writeCatalogFixture(t, f.root, frozenRequiredness1010Path, map[string]any{
		"schema_version": "datapan.official-request-requiredness.frozen.v1", "operations": []any{r.Proof},
	})
	proof.Kind = "provenance"
	writeCatalogFixture(t, f.root, "manifest.json", map[string]any{
		"schema_version": "datapan.release-manifest.v1", "source_registry": source.Path,
		"artifact_count": 3, "artifacts": []releaseManifestArtifact{source, manifest, proof},
	})
	var m catalogManifestOperation
	if err := json.Unmarshal(r.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	p := m.Provenance
	identity := "data_go_kr:" + p.Dataset + ":" + p.Upstream
	// Synthetic runner scaffolding only. Neither a batch digest nor the portal
	// auto-approval flags can supply missing human value approval.
	binding := datago.VerificationContractBinding{
		SchemaVersion: "datapan.runtime-freshness-plan-contract-binding.v1", IdentityKey: identity, SourceID: catalogDataGoSource,
		DatasetID: p.Dataset, OperationKey: p.Upstream, UpstreamAPIID: p.Dataset,
		SourceSnapshotSHA256: source.SHA256, OperationManifestSHA256: manifest.SHA256,
		SourceIdentitySHA256: rotationTestDigest("a"), MethodActionSHA256: rotationTestDigest("b"),
		ParameterContractSHA256: rotationTestDigest("c"), ContractSHA256: rotationTestDigest("d"),
	}
	f.batch = map[string]any{
		"schema_version": "datapan.runtime-freshness-batch.v1", "registry": source.Path,
		"registry_snapshot": map[string]string{"source_sha256": source.SHA256, "operation_manifest_sha256": manifest.SHA256},
		"selection":         map[string]int{"shard_index": 0, "shard_count": 1, "batch_size": 1, "selected_operations": 1},
		"operations":        []any{map[string]any{"identity_key": identity, "dataset_id": p.Dataset, "operation": p.Name, "operation_seq": p.Upstream, "contract_binding": binding}},
	}
	f.writeBatch(t)
	f.wire = map[string]any{
		"schema_version": rotationPlanVersion,
		"context":        map[string]any{"run_id": "1", "run_attempt": "1", "shard_index": 0, "registry_main_sha": f.env["GITHUB_SHA"]},
		"operations":     []any{map[string]any{"op_id": m.ID, "binding_kind": rotationLegacy, "default_params": map[string]string{}, "evidence_refs": []string{}}},
	}
	f.writePlan(t)
	return f
}

func TestCatalogRequiredness1010Rotation(t *testing.T) {
	for _, row := range loadRequiredness1010(t) {
		t.Run(row.Name, func(t *testing.T) {
			f := row.rotation(t)
			assert1010Skipped(t, f, row.Proof != nil)
		})
	}
}

func assert1010Skipped(t *testing.T, f *rotationFixture, flags bool) {
	t.Helper()
	code, out := runRequiredness1010Rotation(t, f)
	if code == exitOK {
		t.Fatalf("blocked rotation returned success: %s", out)
	}
	report, err := readVerificationReport(f.report)
	var receipt rotationReceipt
	wire, receiptErr := os.ReadFile(f.receipt)
	if err != nil || receiptErr != nil || json.Unmarshal(wire, &receipt) != nil {
		t.Fatalf("diagnostic report/receipt missing: %v, %v; %s", err, receiptErr, out)
	}
	want := "missing_required_params"
	if flags {
		want = catalogRequirednessUnavailable // Current CLI only trusts the historical proof.
	}
	data, err := os.ReadFile(f.report)
	if err != nil || receipt.VerificationSHA != catalogScopeSHA(data) || receipt.PlanDigest != f.env[rotationDigestEnv] ||
		len(report.Results) != 1 || len(receipt.Results) != 1 || report.Summary != (datago.VerificationSummary{Total: 1, Skipped: 1}) {
		t.Fatalf("unexpected evidence: %+v; %+v", report, receipt)
	}
	r, delivery := report.Results[0], receipt.Results[0]
	if r.Status != "skipped" || r.Reason != want || len(r.Params) != 0 || r.URL != "" ||
		delivery.Dispatched || delivery.UsedParamsDigest != "" || delivery.OpID != f.wire["operations"].([]any)[0].(map[string]any)["op_id"] {
		t.Fatalf("unexpected rotation result: %+v; %+v", r, delivery)
	}
}

func runRequiredness1010Rotation(t *testing.T, f *rotationFixture) (int, string) {
	t.Helper()
	var out, stderr bytes.Buffer
	env := healthStaticTestEnv(func(name string) (string, bool) {
		if slices.Contains(datago.KeyEnvNames, name) {
			t.Fatal("rotation tried to acquire a credential before approval")
		}
		return f.env.LookupEnv(name)
	})
	code := Run(f.args(), &out, &stderr, env, roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("rotation attempted transport")
		return nil, nil
	}))
	return code, out.String() + stderr.String()
}

func TestCatalogRequiredness1010UnsupportedBindings(t *testing.T) {
	row := loadRequiredness1010(t)[0]
	for _, kind := range []string{"derived", "probe", "official_sample", "official_range_derived", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			f := row.rotation(t)
			binding := f.wire["operations"].([]any)[0].(map[string]any)
			binding["binding_kind"] = kind
			// Even a valid runner plan digest must not authorize these bindings.
			// In particular the derived row carries only one reference, not independent evidence.
			binding["evidence_refs"] = []string{rotationTestDigest("a")}
			binding["default_params"] = map[string]string{"HPID": "synthetic-placeholder"}
			f.writePlan(t)
			assertRequiredness1010Rejected(t, f, errRotationProofInvalid.Error())
		})
	}
}

func TestCatalogRequiredness1010AuthorizationBindings(t *testing.T) {
	row := loadRequiredness1010(t)[0]
	for _, tc := range []struct {
		name, reason string
		mutate       func(*testing.T, *rotationFixture)
	}{
		{"unanchored_derived", errRotationProofMissing.Error(), func(t *testing.T, f *rotationFixture) {
			binding := f.wire["operations"].([]any)[0].(map[string]any)
			binding["binding_kind"] = rotationDerived
			binding["evidence_refs"] = []string{rotationTestDigest("a"), rotationTestDigest("b")}
			binding["default_params"] = map[string]string{"HPID": "synthetic-placeholder"}
			f.writePlan(t)
			delete(f.env, rotationDigestEnv) // A self-hash and two reference-shaped digests are not a runner authorization.
		}},
		{"missing_manifest", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture) {
			if err := os.Remove(filepath.Join(f.root, catalogOperationManifestPath)); err != nil {
				t.Fatal(err)
			}
		}},
		{"ambiguous_binding", errRotationBinding.Error(), func(t *testing.T, f *rotationFixture) {
			rows := f.batch["operations"].([]any)
			f.batch["operations"] = append(rows, rows[0])
			f.writeBatch(t)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := row.rotation(t)
			tc.mutate(t, f)
			assertRequiredness1010Rejected(t, f, tc.reason)
		})
	}
}

func assertRequiredness1010Rejected(t *testing.T, f *rotationFixture, reason string) {
	t.Helper()
	code, out := runRequiredness1010Rotation(t, f)
	var rejection struct{ Error string }
	if code == exitOK || json.Unmarshal([]byte(out), &rejection) != nil || rejection.Error != reason {
		t.Fatalf("plan unexpectedly passed: %d %s", code, out)
	}
	for _, path := range []string{f.report, f.receipt} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("rejected plan produced evidence: %v", err)
		}
	}
}

func (r requiredness1010Row) preflight(t *testing.T) (*catalogAssertionRegistry, datago.VerificationCandidate) {
	t.Helper()
	f := r.rotation(t)
	reg, projection, err := loadRotationProjection(f.registry)
	if err != nil {
		t.Fatal(err)
	}
	candidates, _, err := datago.VerificationCandidates(reg, "", "", 0)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("expected a single candidate: %v", err)
	}
	assertions := openCatalogAssertionRegistryWithProjection(f.registry, candidates, projection, f.env[rotationBatchDigestEnv])
	t.Cleanup(assertions.close)
	if _, _, bound := assertions.boundOperation(candidates[0].Spec, candidates[0].Operation); !bound {
		t.Fatal("exact source, manifest and batch must bind before testing proof admission")
	}
	return assertions, candidates[0]
}

// Simulate only the admission seam for #1010's currently unsupported proof
// format. The digest is the captured interim, not a proposed runtime pin.
// Do not replace boundOperation, scope computation, or requirednessFor with a
// test implementation. This test deliberately does not authorize dispatch.
func (r requiredness1010Row) admitProof(t *testing.T, assertions *catalogAssertionRegistry, candidate datago.VerificationCandidate) {
	t.Helper()
	key, manifest, bound := assertions.boundOperation(candidate.Spec, candidate.Operation)
	proof := r.Proof.catalogRequirednessProof
	proof.OperationPointer = r.Proof.Source.OperationPointer // Frozen v1 nests the pointer.
	scope := catalogRequirednessScope(r.registry(t), 0, proof)
	if !bound || manifest.ID != proof.OperationID || scope == "" || scope != proof.Scope {
		t.Fatalf("fixture must match the actual operation and requiredness scope: got %s, want %s", scope, proof.Scope)
	}
	sha := readRequiredness1010(t).Snapshots[1].SHA
	c := r.Coverage[sha]
	if c.Status != "additional_candidate" || c.Identity != "data_go_kr:"+key.dataset+":"+key.upstream || len(c.Slots) != len(proof.Parameters) {
		t.Fatal("fixture has no matching candidate proof")
	}
	assertions.requiredness = catalogRequirednessIndex{digest: sha, rows: map[catalogOperationKey]catalogRequirednessProof{key: proof}}
	assertions.requirednessScopes = map[catalogOperationKey]string{key: scope}
}

func TestCatalogRequiredness1010FlagsAreNotValues(t *testing.T) {
	for _, row := range loadRequiredness1010(t) {
		if row.Proof == nil {
			continue
		}
		t.Run(row.Name, func(t *testing.T) {
			_, candidate := row.preflight(t)
			proof := make(map[string]bool)
			for name, fact := range row.Proof.Parameters {
				proof[name] = *fact.Required
			}
			_, valid := datago.CatalogVerificationRequiredness(&candidate, proof)
			if !valid {
				t.Fatal("flags did not match the actual canonical request parameters")
			}
			a := app{env: fakeEnv{"DATAPAN_DATA_GO_KR_KEY": catalogFixtureSecret}}
			plan, _, err := a.requestPlanWithInputs(candidate.Spec, candidate.Operation, candidate.Params, &candidate)
			if row.Name == "mixed" {
				if err == nil || candidate.SkipReason != "missing_required_params" {
					t.Fatal("required flags became executable values")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(plan.URL)
			if err != nil {
				t.Fatal(err)
			}
			for name := range proof {
				if _, ok := candidate.Params[name]; ok || u.Query().Has(name) {
					t.Fatalf("requiredness flag became an input value for %q", name)
				}
			}
		})
	}
}

// Always exercise the counterfactual. Only the reviewed historical pin can
// tolerate the known gap, and only while the real rotation stays blocked.
// Never roll these baseline constants forward with a production pin update.
const reviewedPath = "contracts/official-request-requiredness/49090621613.json"
const reviewedSHA = "5145af7fb9b17fe5a7a6c3bd7b53deac5f0c2720283124bf04aab0860bab9c65"

func historical1010Pin() bool {
	return catalogRequirednessPath == reviewedPath && catalogRequirednessSHA256 == reviewedSHA && os.Getenv("DATAPAN_TEST_1010_REPIN_GATE") != "1"
}

func TestCatalogRequiredness1010RepinAcceptance(t *testing.T) {
	for _, row := range loadRequiredness1010(t) {
		if row.Name != "all_false_first" && row.Name != "all_false_second" {
			continue
		}
		t.Run(row.Name, func(t *testing.T) {
			assertions, candidate := row.preflight(t)
			if !rotationAutoApproved(candidate.Operation) || candidate.SkipReason != "missing_required_params" {
				t.Fatal("control must be portal-auto-approved, but missing caller inputs before flags")
			}
			var m struct {
				Eligibility   struct{ Status string }
				CallReadiness struct{ Status string } `json:"call_readiness"`
			}
			if err := json.Unmarshal(row.Manifest, &m); err != nil || m.Eligibility.Status != "approval_required" || m.CallReadiness.Status != "approval_required" {
				t.Fatal("fixture does not have an approval_required operation manifest")
			}
			control := candidate
			if d, ok := assertions.requirednessFor(&control); ok || d.SkipReason != catalogRequirednessUnavailable {
				t.Fatal("untrusted frozen proof passed preflight")
			}
			row.admitProof(t, assertions, candidate)
			diagnostic, eligible := assertions.requirednessFor(&candidate)
			if historical1010Pin() && eligible && diagnostic.SkipReason == "" && candidate.SkipReason == "" && diagnostic.ProofSHA256 != "" {
				t.Log("historical pin only: flags-only admission would bypass approval; repin blocked")
				return
			}
			if eligible || diagnostic.SkipReason != "approval_required" {
				t.Fatalf("REPIN BLOCKED: %s:%s requires manifest approval; eligible=%t diagnostic=%q candidate=%q", candidate.Spec.ID, candidate.Operation.Name, eligible, diagnostic.SkipReason, candidate.SkipReason)
			}
		})
	}
}

func TestCatalogRequiredness1010PlannedAndUndeliveredAreNotVerified(t *testing.T) {
	f := loadRequiredness1010(t)[0].rotation(t)
	var stdout, stderr bytes.Buffer
	a := app{stdout: &stdout, stderr: &stderr, env: forbidCredentialLookup{t}}
	// Call the command boundary directly, bypassing unrelated install discovery.
	planPath := filepath.Join(t.TempDir(), "preview.json")
	if code := a.catalogVerifyPlan([]string{"--registry", f.registry, "--output", planPath}, true); code != exitOK {
		t.Fatalf("preview failed: %s", stderr.String())
	}
	var plan catalogVerificationPlanReport
	data, err := os.ReadFile(planPath)
	if err != nil || json.Unmarshal(data, &plan) != nil || plan.Summary.PlannedOperations != 1 || plan.Summary.EvidenceTotal != 0 {
		t.Fatalf("planned work was reported as evidence: %+v; %v", plan.Summary, err)
	}
	code, out := runRequiredness1010Rotation(t, f)
	if code == exitOK {
		t.Fatalf("expected skipped report: %s", out)
	}
	report, err := readVerificationReport(f.report)
	if err != nil || report.Summary.Verified != 0 || report.Summary.Skipped != 1 {
		t.Fatalf("skipped report counted as verification: %+v; %v", report.Summary, err)
	}
	// Force the second atomic write to fail. Report bytes alone do not imply
	// a completed rotation handoff, even if a process can read them back.
	undelivered := filepath.Join(t.TempDir(), "report-without-receipt.json")
	missingReceipt := filepath.Join(t.TempDir(), "not-created", "receipt.json")
	if err := writeRotationEvidence(undelivered, missingReceipt, report, rotationReceipt{}); err == nil {
		t.Fatal("partial rotation publication returned success")
	}
	if _, err := os.Stat(undelivered); err != nil {
		t.Fatalf("test never reached the receipt-write boundary: %v", err)
	}
	if _, err := os.Stat(missingReceipt); !os.IsNotExist(err) {
		t.Fatalf("expected no consumer receipt: %v", err)
	}
}

func apply1010Flags(t *testing.T, op map[string]any, p catalogRequirednessProof) bool {
	t.Helper()
	matched := map[string]bool{}
	allFalse := true
	for _, item := range op["request_params"].([]any) {
		param := item.(map[string]any)
		name := param["name"].(string)
		fact, found := p.Parameters[name]
		if !found {
			continue
		}
		if matched[name] || fact.Required == nil || fact.Location != "query" {
			t.Fatalf("ambiguous or invalid flag: %s", name)
		}
		param["required"] = *fact.Required
		matched[name] = true
		allFalse = allFalse && !*fact.Required
	}
	if len(matched) == 0 || len(matched) != len(p.Parameters) {
		t.Fatal("unmatched flags")
	}
	return allFalse
}

// Valid derived inputs clear the legacy missing-parameter reason. Consequently
// an approval decision must deny eligibility, not merely set a transient skip.
func TestCatalogRequiredness1010ValidDerivedOverlay(t *testing.T) {
	row := loadRequiredness1010(t)[0]
	assertions, c := row.preflight(t)
	params := map[string]string{}
	for name := range row.Proof.Parameters {
		params[name] = "synthetic-placeholder"
	}
	overlay := rotationOperation{Kind: rotationDerived, Params: params}
	control := c
	if !rotationDerivedEndpoint(c.Operation.Endpoint) || !rotationCandidateInputs(&control, overlay) || control.SkipReason != "" {
		t.Fatal("control overlay must clear all missing inputs")
	}
	f := row.rotation(t)
	binding := f.wire["operations"].([]any)[0].(map[string]any)
	binding["binding_kind"] = rotationDerived
	binding["default_params"] = params
	binding["evidence_refs"] = []string{rotationTestDigest("a"), rotationTestDigest("b")}
	f.writePlan(t)
	assert1010Skipped(t, f, true)
	row.admitProof(t, assertions, c)
	diagnostic, eligible := assertions.requirednessFor(&c)
	if !rotationCandidateInputs(&c, overlay) {
		t.Fatal("matched overlay was not applicable after admission")
	}
	if historical1010Pin() && eligible && diagnostic.SkipReason == "" && c.SkipReason == "" {
		t.Log("known unsafe admission: derived overlay clears the candidate skip")
		return
	}
	if eligible || diagnostic.SkipReason != "approval_required" {
		t.Fatalf("REPIN BLOCKED: derived inputs must not override approval: eligible=%t reason=%q", eligible, diagnostic.SkipReason)
	}
}
