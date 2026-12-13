package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/StatPan/datapan-cli/internal/datago"
)

// Supply the frozen public inputs as flat files, never a live install. All three
// snapshots are mandatory; replay.json and reviewedSHA pin inputs without vendoring
// the registry. The default regression guard runs separately without this data.
func TestCatalogRequiredness1010Cohort(t *testing.T) {
	dir := os.Getenv("DATAPAN_TEST_1010_COHORT")
	if dir == "" {
		t.Skip("set DATAPAN_TEST_1010_COHORT to the offline fixture directory")
	}
	fixture := readRequiredness1010(t)
	read := func(name, digest string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if catalogScopeSHA(b) != digest {
			t.Fatalf("unexpected %s digest", name)
		}
		return b
	}
	frozen := map[string]string{}
	for line := range strings.Lines(string(read("plan.tsv", fixture.Plan))) {
		cols := strings.Split(strings.TrimRight(line, "\r\n"), "\t")
		if len(cols) < 3 {
			t.Fatal("malformed plan")
		}
		if cols[2] == "missing_required_params" {
			if _, ok := frozen[cols[0]]; ok {
				t.Fatal("duplicate frozen identity")
			}
			frozen[cols[0]] = ""
		}
	}
	if len(frozen) != 6246 {
		t.Fatal("incomplete denominator")
	}
	var manifest struct {
		Operations []struct {
			catalogManifestOperation
			Eligibility struct {
				Status string
				Reason string `json:"excluded_reason"`
			}
		}
	}
	manifestBytes := read("base-operation-manifest.json", fixture.Manifest)
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	identity := func(dataset, seq string) string { return "data_go_kr:" + dataset + ":" + seq }
	for _, op := range manifest.Operations {
		id := identity(op.Provenance.Dataset, op.Provenance.Upstream)
		prev, ok := frozen[id]
		if !ok {
			continue
		}
		if prev != "" || !validSHA256Digest(op.ID) || op.Eligibility.Status != "approval_required" || op.Eligibility.Reason != "required_parameter_approval" {
			t.Fatalf("manifest boundary drift: %s", id)
		}
		frozen[id] = op.ID
	}
	var docs []json.RawMessage
	if err := json.Unmarshal(read("data-go-kr.registry.json", fixture.Registry), &docs); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"interim.json", "interim-reproducible.json", "pass1-2d1175f1.json"} {
		t.Run(name, func(t *testing.T) {
			snapshot := fixture.Snapshots[i]
			var proof struct {
				Coverage   []struct{ Identity, Status string }
				Operations []struct {
					catalogRequirednessProof
					Source struct {
						Pointer string `json:"operation_pointer"`
					} `json:"source"`
				}
			}
			if err := json.Unmarshal(read(name, snapshot.SHA), &proof); err != nil {
				t.Fatal(err)
			}
			statuses, counts := map[string]string{}, map[string]int{}
			for _, c := range proof.Coverage {
				if frozen[c.Identity] == "" || statuses[c.Identity] != "" || c.Status == "" {
					t.Fatalf("bad coverage join: %s", c.Identity)
				}
				statuses[c.Identity] = c.Status
				counts[c.Status]++
			}
			if len(statuses) != 6246 || !maps.Equal(counts, snapshot.Counts) {
				t.Fatalf("coverage drift: %v", counts)
			}
			facts := map[string]catalogRequirednessProof{}
			for _, p := range proof.Operations {
				id := identity(p.Dataset, p.Sequence)
				if statuses[id] != "additional_candidate" || frozen[id] != p.OperationID || facts[id].OperationID != "" || len(p.Parameters) == 0 {
					t.Fatalf("bad proof join: %s", id)
				}
				p.OperationPointer = p.Source.Pointer
				facts[id] = p.catalogRequirednessProof
			}
			if len(facts) != counts["additional_candidate"] {
				t.Fatal("missing proof")
			}
			projection := project1010Cohort(t, docs, frozen, statuses, facts)
			if len(statuses) != 0 || projection.allFalse != snapshot.AllFalse || len(projection.cohort) != 6246 {
				t.Fatalf("unjoined=%d all-false=%d", len(statuses), projection.allFalse)
			}
			historical := read("historical-replay.json", reviewedSHA)
			r := open1010Projection(t, projection.projected, manifestBytes, historical, projection.cohort)
			defer r.close()
			current := map[string]int{}
			for _, c := range projection.cohort {
				key, m, bound := r.boundOperation(c.Spec, c.Operation)
				if !bound || m.ID != frozen[identity(key.dataset, key.upstream)] {
					t.Fatalf("canonical binding failed: %s %s", c.Spec.ID, c.Operation.Name)
				}
				d, eligible := r.requirednessFor(&c)
				if projection.existing[key] && (d.ProofSHA256 != reviewedSHA || d.OperationID != m.ID) {
					t.Fatalf("missing historical proof: %v", key)
				}
				if _, newProof := projection.admitted[key]; newProof {
					if eligible || d.SkipReason != catalogRequirednessUnavailable {
						t.Fatalf("untrusted proof accepted: %v", key)
					}
				} else if d.SkipReason != "missing_required_params" || c.SkipReason != "missing_required_params" {
					t.Fatalf("unexpected historical or unresolved row: %v %+v", key, d)
				}
				current[d.SkipReason]++
			}
			// Replace only the proof index for the counterfactual. Recompute all
			// scopes from the independently decoded canonical source, never the proof.
			historicalRows := r.requiredness.rows
			r.requiredness = catalogRequirednessIndex{digest: snapshot.SHA, rows: projection.admitted}
			var err error
			r.canonical, err = r.selectedCanonicalOperations(r.artifacts[healthOperationPlanSourceRegistryPath], projection.wanted)
			if err != nil {
				t.Fatal(err)
			}
			simulated := map[string]int{}
			violations := 0
			overlays, after := 0, 0
			for _, c := range projection.cohort {
				key, m, bound := r.boundOperation(c.Spec, c.Operation)
				if !bound {
					t.Fatalf("lost canonical binding: %v", key)
				}
				p, ok := projection.admitted[key]
				if !ok {
					continue
				}
				if _, overlap := historicalRows[key]; overlap || p.OperationID != m.ID || p.Scope == "" || r.requirednessScopes[key] != p.Scope {
					t.Fatalf("bad admitted scope: %v got=%s want=%s", key, r.requirednessScopes[key], p.Scope)
				}
				original := maps.Clone(c.Params)
				d, eligible := r.requirednessFor(&c)
				for name, value := range c.Params {
					if prior, ok := original[name]; !ok || prior != value {
						t.Fatalf("introduced value: %v", key)
					}
				}
				overlay := map[string]string{}
				for name := range p.Parameters {
					overlay[name] = "1234567"
				}
				derived := c
				if rotationCandidateInputs(&derived, rotationOperation{Kind: rotationDerived, Params: overlay}) {
					overlays++
					if eligible && derived.SkipReason == "" {
						after++
					}
				}
				if d.ProofSHA256 != snapshot.SHA || d.OperationID != p.OperationID {
					t.Fatalf("proof did not reach admission: %v %+v", key, d)
				}
				if !eligible && d.SkipReason == "approval_required" {
					simulated["approval_required"]++
					continue
				}
				if eligible && c.SkipReason == "" {
					simulated["runnable"]++
				} else {
					simulated[d.SkipReason]++
				}
				violations++
			}
			t.Logf("bound=6246/6246 approval_required=6246/6246 candidates=%d all-false=%d current=%v simulated=%v missing-denials=%d valid-overlays=%d runnable-after-overlay=%d coverage=%v", len(facts), projection.allFalse, current, simulated, violations, overlays, after, counts)
			// Eight inputs in each snapshot fail the overlay shape checks.
			if overlays != len(facts)-8 {
				t.Fatalf("derived overlay coverage drift: %d of %d", overlays, len(facts))
			}
			if historical1010Pin() && after == overlays && violations == len(facts) && simulated["runnable"] == projection.allFalse && simulated["missing_required_params"] == len(facts)-projection.allFalse {
				return
			}
			if violations != 0 {
				t.Fatalf("REPIN BLOCKED: %d/%d admitted proofs lack explicit eligibility denial", violations, len(facts))
			}
		})
	}
}

// Rebind only the source reference after flag projection. Preserve every
// manifest operation (including approval) and the pinned historical proof.
func open1010Projection(t *testing.T, docs []json.RawMessage, manifestBytes, historical []byte, cohort []datago.VerificationCandidate) *catalogAssertionRegistry {
	t.Helper()
	root := t.TempDir()
	source := writeCatalogFixture(t, root, healthOperationPlanSourceRegistryPath, docs)
	source.Kind = "registry"
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["source_snapshot"] = catalogScopeJSON(fixtureArtifactRef(source))
	ops := writeCatalogFixture(t, root, catalogOperationManifestPath, manifest)
	ops.Kind = "data_go_kr_operation_manifest"
	proof := writeCatalogFixture(t, root, reviewedPath, historical)
	proof.Kind = "provenance"
	writeCatalogFixture(t, root, "manifest.json", map[string]any{"schema_version": "datapan.release-manifest.v1", "source_registry": source.Path, "artifact_count": 3, "artifacts": []releaseManifestArtifact{source, ops, proof}})
	r := openCatalogAssertionRegistry(filepath.Join(root, source.Path), cohort)
	if r == nil || !r.ready || r.requiredness.digest != reviewedSHA {
		t.Fatal("historical release failed to bind")
	}
	return r
}

type projection1010 struct {
	cohort           []datago.VerificationCandidate
	projected        []json.RawMessage
	admitted         map[catalogOperationKey]catalogRequirednessProof
	existing, wanted map[catalogOperationKey]bool
	allFalse         int
}

func project1010Cohort(t *testing.T, docs []json.RawMessage, frozen, statuses map[string]string, facts map[string]catalogRequirednessProof) projection1010 {
	t.Helper()
	var cohort []datago.VerificationCandidate
	var projected []json.RawMessage
	wanted := map[catalogOperationKey]bool{}
	existing := map[catalogOperationKey]bool{}
	admitted := map[catalogOperationKey]catalogRequirednessProof{}
	allFalse := 0
	for _, doc := range docs {
		var spec datago.Spec
		if err := json.Unmarshal(doc, &spec); err != nil {
			t.Fatal(err)
		}
		var dataset map[string]json.RawMessage
		var ops []json.RawMessage
		for j, op := range spec.Operations {
			key, ok := catalogCandidateOperationKey(spec, op)
			if !ok {
				continue
			}
			id := catalogDataGoSource + ":" + key.dataset + ":" + key.upstream
			if frozen[id] == "" {
				continue
			}
			if statuses[id] == "" {
				t.Fatalf("duplicate registry operation: %s", id)
			}
			wanted[key] = true
			existing[key] = statuses[id] == "already_materialized"
			delete(statuses, id)
			original, _ := datago.VerificationParams(spec, op)
			p, hasProof := facts[id]
			if hasProof {
				if ops == nil {
					if err := json.Unmarshal(doc, &dataset); err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal(dataset["operations"], &ops); err != nil {
						t.Fatal(err)
					}
				}
				var obj map[string]any
				if err := json.Unmarshal(ops[j], &obj); err != nil {
					t.Fatal(err)
				}
				if apply1010Flags(t, obj, p) {
					allFalse++
				}
				admitted[key] = p
				ops[j] = catalogScopeJSON(obj)
				op = datago.Operation{}
				if err := json.Unmarshal(ops[j], &op); err != nil {
					t.Fatal(err)
				}
			}
			single := spec
			single.Operations = []datago.Operation{op}
			candidates, _, err := datago.VerificationCandidates(datago.NewRegistry([]datago.Spec{single}), "", "", 0)
			if err != nil || len(candidates) != 1 {
				t.Fatalf("bad candidate: %s", id)
			}
			c := candidates[0]
			if !maps.Equal(original, c.Params) {
				t.Fatalf("projected input drift: %s", id)
			}
			cohort = append(cohort, c)
		}
		if ops != nil {
			dataset["operations"] = catalogScopeJSON(ops)
			doc = catalogScopeJSON(dataset)
		}
		projected = append(projected, doc)
	}
	return projection1010{cohort, projected, admitted, existing, wanted, allFalse}
}
