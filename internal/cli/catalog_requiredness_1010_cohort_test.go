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

// Supply the frozen public inputs as flat files, never a live install. Both
// snapshots are mandatory; replay.json pins the exact bytes without vendoring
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
	if err := json.Unmarshal(read("base-operation-manifest.json", fixture.Manifest), &manifest); err != nil {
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
	for i, name := range []string{"interim.json", "interim-reproducible.json"} {
		t.Run(name, func(t *testing.T) {
			snapshot := fixture.Snapshots[i]
			var proof struct {
				Coverage   []struct{ Identity, Status string }
				Operations []catalogRequirednessProof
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
				facts[id] = p
			}
			if len(facts) != counts["additional_candidate"] {
				t.Fatal("missing proof")
			}
			reasons := map[string]int{}
			allFalse := 0
			for _, doc := range docs {
				var spec datago.Spec
				if err := json.Unmarshal(doc, &spec); err != nil {
					t.Fatal(err)
				}
				var raw struct{ Operations []json.RawMessage }
				for j, op := range spec.Operations {
					key, ok := catalogCandidateOperationKey(spec, op)
					if !ok {
						continue
					}
					id := identity(key.dataset, key.upstream)
					if frozen[id] == "" {
						continue
					}
					if statuses[id] == "" {
						t.Fatalf("duplicate registry operation: %s", id)
					}
					status := statuses[id]
					delete(statuses, id)
					original, _ := datago.VerificationParams(spec, op)
					p, hasProof := facts[id]
					if hasProof {
						if raw.Operations == nil {
							if err := json.Unmarshal(doc, &raw); err != nil {
								t.Fatal(err)
							}
						}
						var obj map[string]any
						if err := json.Unmarshal(raw.Operations[j], &obj); err != nil {
							t.Fatal(err)
						}
						if apply1010Flags(t, obj, p) {
							allFalse++
						}
						op = datago.Operation{}
						if err := json.Unmarshal(catalogScopeJSON(obj), &op); err != nil {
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
					// No frozen proof is trusted by the current release. Test that fallback
					// cannot authorize these projected flags or turn them into values.
					d, eligible := (&catalogAssertionRegistry{}).requirednessFor(&c)
					want := "missing_required_params"
					if hasProof || status == "already_materialized" {
						want = catalogRequirednessUnavailable
					}
					if d.SkipReason != want || (eligible && c.SkipReason != want) || !maps.Equal(original, c.Params) {
						t.Fatalf("unapproved execution or input drift: %s", id)
					}
					reasons[d.SkipReason]++
					if hasProof {
						check1010Values(t, c, p, original)
					}
				}
			}
			if len(statuses) != 0 || allFalse != snapshot.AllFalse {
				t.Fatalf("unjoined=%d all-false=%d", len(statuses), allFalse)
			}
			t.Logf("approval_required=6246/6246 candidates=%d all-false=%d preflight=%v coverage=%v", len(facts), allFalse, reasons, counts)
		})
	}
}

// Inspect the parameter layer separately from eligibility. It may omit a
// placeholder, but even a fully matched proof cannot manufacture an input.
func check1010Values(t *testing.T, c datago.VerificationCandidate, p catalogRequirednessProof, original map[string]string) {
	t.Helper()
	flags := map[string]bool{}
	for name, fact := range p.Parameters {
		flags[name] = *fact.Required
	}
	if _, ok := datago.CatalogVerificationRequiredness(&c, flags); !ok {
		t.Fatalf("unmatched parameter proof: %s", p.OperationID)
	}
	for name, value := range c.Params {
		if prior, ok := original[name]; !ok || value != prior {
			t.Fatalf("flag introduced a value: %s", p.OperationID)
		}
	}
}
