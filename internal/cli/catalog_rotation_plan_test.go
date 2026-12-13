package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

const rotationGoldenPlan = `{"context":{"registry_main_sha":"6501e664652512b6b49db8c3a356671fc77df074","run_attempt":"2","run_id":"123456789","shard_index":0},"operations":[{"binding_kind":"legacy","default_params":{},"evidence_refs":[],"op_id":"e40a1a2bbe265f1b1e8449a580944979a60c05caf214d67dc479085dc7b01fd3"},{"binding_kind":"derived","default_params":{"cond[BASE_DATE::EQ]":"20261120","cond[OPN_ATMY_GRP_CD::EQ]":"1234567"},"evidence_refs":["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"],"op_id":"9d9eadb9625a819778dee043fc7c6a9512134954d8a31c926fd87f33c342f53e"}],"plan_digest":"8f444fc6579edd94713481588f39e9f81ae444b64a24189e4bda572daaf1237d","schema_version":"datapan.rotation-input-plan.v1"}`

func TestCatalogRotationRegistryGoldenVectors(t *testing.T) {
	const digest = "8f444fc6579edd94713481588f39e9f81ae444b64a24189e4bda572daaf1237d"
	plan, err := decodeRotationPlan([]byte(rotationGoldenPlan), digest)
	if err != nil || len(plan.Operations) != 2 || plan.Digest != digest {
		t.Fatal("Registry golden plan did not authenticate")
	}
	if got := catalogScopeSHA(catalogScopeJSON(plan.Operations[1].Params)); got != "388f2b5b366d258618c76661a7bbcefa093c4c800b95264f525414f146edc81f" {
		t.Fatalf("overlay golden SHA %s", got)
	}
	unicode := map[string]string{"emoji-codepoint": "𐀀", "literal": "\u2028\u2029", "q": "\n\r\t\"", "raw": "\u2028\u2029", "한글": "A<&>+%"}
	if got := catalogScopeSHA(catalogScopeJSON(unicode)); got != "7cc0186bf22cea6720811ac34ef84aacec13906995442c2cfc2acbbc567ef733" {
		t.Fatalf("Unicode golden SHA %s", got)
	}
	if got := string(catalogScopeJSON(map[string]string{"key": `\u2028` + "\u2028"})); got != `{"key":"\\u2028`+"\u2028"+`"}` {
		t.Fatalf("escaped-backslash value changed: %q", got)
	}
}

func TestCatalogRotationPlanStrictShape(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{"unknown-field", `"run_id":"123456789"`, `"run_id":"123456789","private":"no"`},
		{"case-alias", `"run_id"`, `"RUN_ID"`},
		{"duplicate", `"run_attempt":"2"`, `"run_attempt":"2","run_attempt":"2"`},
		{"escaped-duplicate", `"run_attempt":"2"`, `"run_attempt":"2","run_\u0061ttempt":"2"`},
		{"case-duplicate", `"run_attempt":"2"`, `"run_attempt":"2","RUN_ATTEMPT":"2"`},
		{"null-params", `"default_params":{}`, `"default_params":null`},
		{"null-ref-list", `"evidence_refs":[]`, `"evidence_refs":null`},
		{"empty-refs", `"evidence_refs":["` + rotationTestDigest("a") + `","` + rotationTestDigest("b") + `"]`, `"evidence_refs":[]`},
		{"duplicate-ref", rotationTestDigest("b"), rotationTestDigest("a")},
		{"wrong-value-type", `"1234567"`, `1234567`},
		{"legacy-overlay", `"default_params":{}`, `"default_params":{"q":"x"}`},
		{"invalid-utf8", `"1234567"`, "\"\xFF\""},
		{"unpaired-surrogate", `"1234567"`, `"\uD800"`},
		{"negative-zero", `"shard_index":0`, `"shard_index":-0`},
		{"leading-zero-run", `"123456789"`, `"0123456789"`},
		{"fractional-index", `"shard_index":0`, `"shard_index":0.0`},
		{"repeated-operation", `9d9eadb9625a819778dee043fc7c6a9512134954d8a31c926fd87f33c342f53e`, `e40a1a2bbe265f1b1e8449a580944979a60c05caf214d67dc479085dc7b01fd3`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := strings.Replace(rotationGoldenPlan, tc.before, tc.after, 1)
			if original == rotationGoldenPlan {
				t.Fatal("fixture did not change")
			}
			// Grant a fresh independent digest over the malformed shape if Go
			// can represent it, without repairing the original wire bytes.
			dec := json.NewDecoder(strings.NewReader(original))
			dec.UseNumber()
			var wire map[string]any
			if err := dec.Decode(&wire); err != nil {
				t.Fatal(err)
			}
			prior := wire["plan_digest"].(string)
			delete(wire, "plan_digest")
			digest := catalogScopeSHA(catalogScopeJSON(wire))
			original = strings.Replace(original, prior, digest, 1)
			if _, err := decodeRotationPlan([]byte(original), digest); err == nil {
				t.Fatal("malformed plan authenticated")
			}
		})
	}
	for _, data := range []string{"\ufeff" + rotationGoldenPlan, rotationGoldenPlan + `{}`} {
		if _, err := decodeRotationPlan([]byte(data), "8f444fc6579edd94713481588f39e9f81ae444b64a24189e4bda572daaf1237d"); err == nil {
			t.Fatal("invalid framing accepted")
		}
	}
}
