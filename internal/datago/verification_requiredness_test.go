package datago

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
)

func requirednessCandidate(t *testing.T, requestParams string) VerificationCandidate {
	t.Helper()
	var spec Spec
	if err := json.Unmarshal([]byte(`{"id":"1","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://apis.data.go.kr/test/list","default_params":{"explicitDefault":"D","apiKey":"auth-fixture"},"request_params":`+requestParams+`}],"smoke":{"operation":"list","params":{"supplied":"S"}}}`), &spec); err != nil {
		t.Fatal(err)
	}
	candidates, _, err := VerificationCandidates(NewRegistry([]Spec{spec}), "", "", 0)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("expected one candidate: %v", err)
	}
	return candidates[0]
}

func TestCatalogVerificationRequirednessMixed(t *testing.T) {
	candidate := requirednessCandidate(t, `[
		{"name":"omittable","required":false}, {"name":"mustSupply","required":true},
		{"name":"pageNo","required":true}, {"name":"numOfRows","required":false},
		{"name":"_type","required":false}, {"name":"year","required":false},
		{"name":"explicitDefault","required":false}, {"name":"supplied","required":false},
		{"name":"absent"}, {"name":"serviceKey","required":true}
	]`)
	trace, valid := CatalogVerificationRequiredness(&candidate, map[string]bool{
		"omittable": false, "mustSupply": true, "pageNo": true, "numOfRows": false, "_type": false,
		"year": false, "explicitDefault": false, "supplied": false, "serviceKey": true,
	})
	if !valid || !slices.Equal(candidate.MissingParams, []string{"mustSupply", "absent"}) || candidate.SkipReason != "missing_required_params" {
		t.Fatalf("unexpected eligibility: valid=%t missing=%v reason=%s", valid, candidate.MissingParams, candidate.SkipReason)
	}
	want := map[string]string{"mustSupply": "", "absent": "", "pageNo": "1", "numOfRows": "1", "explicitDefault": "D", "supplied": "S"}
	if !maps.Equal(candidate.Params, want) {
		t.Fatalf("unexpected effective params: %v", candidate.Params)
	}
	for name, rule := range map[string]ParameterRequiredness{"pageNo": {true, "registry"}, "omittable": {false, "registry"}, "absent": {true, "legacy_heuristic"}} {
		if trace[name] != rule {
			t.Fatalf("%s decision: %+v", name, trace[name])
		}
	}
	if _, leaked := trace["serviceKey"]; leaked {
		t.Fatal("auth parameter was included in requiredness diagnostics")
	}
}

func TestCatalogVerificationRequirednessRejectsMalformedOrUnprovedFlags(t *testing.T) {
	for _, tc := range []struct {
		name, params string
		proof        map[string]bool
	}{
		{"null", `[{"name":"q","required":null}]`, nil},
		{"string", `[{"name":"q","required":"false"}]`, nil},
		{"number", `[{"name":"q","required":0}]`, nil},
		{"duplicate_field", `[{"name":"q","required":true,"required":false}]`, map[string]bool{"q": false}},
		{"mis_cased_field", `[{"name":"q","Required":false}]`, map[string]bool{"q": false}},
		{"duplicate_row", `[{"name":"q","required":false},{"name":"Q"}]`, map[string]bool{"q": false}},
		{"absent_registry", `[{"name":"q"}]`, map[string]bool{"q": false}},
		{"absent_proof", `[{"name":"q","required":false}]`, nil},
		{"conflicting", `[{"name":"q","required":true}]`, map[string]bool{"q": false}},
		{"case_mismatch", `[{"name":"Q","required":false}]`, map[string]bool{"q": false}},
		{"path_evidence", `[{"name":"q","required":false,"location":"path"}]`, map[string]bool{"q": false}},
		{"auth_metadata_mismatch", `[{"name":"q","required":false,"auth":true}]`, map[string]bool{"q": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := requirednessCandidate(t, tc.params)
			if _, valid := CatalogVerificationRequiredness(&candidate, tc.proof); valid {
				t.Fatal("untrusted metadata passed preflight")
			}
		})
	}
}

func TestCatalogVerificationRequirednessWithoutMetadata(t *testing.T) {
	candidate := requirednessCandidate(t, `[{"name":"q"},{"name":"pageNo"},{"name":"supplied"}]`)
	params := maps.Clone(candidate.Params)
	missing := slices.Clone(candidate.MissingParams)
	trace, valid := CatalogVerificationRequiredness(&candidate, nil)
	if !valid || !maps.Equal(candidate.Params, params) || !slices.Equal(candidate.MissingParams, missing) || trace["pageNo"] != (ParameterRequiredness{false, "legacy_heuristic"}) || trace["q"] != (ParameterRequiredness{true, "legacy_heuristic"}) {
		t.Fatalf("legacy plan changed: valid=%t trace=%+v", valid, trace)
	}
}

func TestCatalogVerificationRequirednessOverridesOptionalName(t *testing.T) {
	candidate := requirednessCandidate(t, `[{"name":"pageNo","required":true}]`)
	candidate.Params["pageNo"] = " " // A blank input cannot satisfy an official requirement.
	if candidate.SkipReason != "" {
		t.Fatalf("legacy candidate already skipped: %s", candidate.SkipReason)
	}
	if _, valid := CatalogVerificationRequiredness(&candidate, map[string]bool{"pageNo": true}); !valid || !slices.Equal(candidate.MissingParams, []string{"pageNo"}) || candidate.SkipReason != "missing_required_params" {
		t.Fatalf("explicit true did not override the optional-name heuristic: %v", candidate.MissingParams)
	}
}
