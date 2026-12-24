package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const reuseBaseline100 = `{
  "dataset": "synthetic-area-counts",
  "version": "1.0.0",
  "required": {"area": "string", "count": "integer"},
  "optional": {},
  "rows": [{"area": "A", "count": 17}]
}`

const reuseCandidate110 = `{
  "dataset": "synthetic-area-counts",
  "version": "1.1.0",
  "required": {"area": "string", "count": "integer"},
  "optional": {"unit": "string"},
  "rows": [{"area": "A", "count": 23, "unit": "shops"}]
}`

const reuseCandidate200 = `{
  "dataset": "synthetic-area-counts",
  "version": "2.0.0",
  "required": {"area": "string"},
  "optional": {},
  "rows": [{"area": "A"}]
}`

type reuseDecisionForTest struct {
	OK               bool             `json:"ok"`
	Status           string           `json:"status"`
	Dataset          string           `json:"dataset"`
	ConsumerVersion  string           `json:"consumer_version"`
	BaselineVersion  string           `json:"baseline_version"`
	CandidateVersion string           `json:"candidate_version"`
	BaselineSHA256   string           `json:"baseline_sha256"`
	CandidateSHA256  string           `json:"candidate_sha256"`
	MissingRequired  []string         `json:"missing_required"`
	TypeChanged      []string         `json:"type_changed"`
	Projection       []map[string]any `json:"projection"`
}

func writeReuseTestFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runReuseCheck(t *testing.T, baseline, candidate string, extra ...string) (int, string, string) {
	t.Helper()
	args := []string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, "--json"}
	args = append(args, extra...)
	return runTest(args, fakeEnv{}, nil)
}

func decodeReuseTestJSON(t *testing.T, stdout string) reuseDecisionForTest {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
		t.Fatalf("decode decision JSON: %v\n%s", err, stdout)
	}
	var decision reuseDecisionForTest
	decoder := json.NewDecoder(bytes.NewReader([]byte(stdout)))
	decoder.UseNumber()
	if err := decoder.Decode(&decision); err != nil {
		t.Fatalf("decode decision: %v\n%s", err, stdout)
	}
	return decision
}

func reuseDecisionMapForTest(t *testing.T, stdout string) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader([]byte(stdout)))
	decoder.UseNumber()
	var value map[string]any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode JSON map: %v\n%s", err, stdout)
	}
	return value
}

func reuseSHA256ForTest(body string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
}

func TestCatalogCheckReuseCompatible(t *testing.T) {
	t.Run("unchanged", func(t *testing.T) {
		dir := t.TempDir()
		baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
		candidate := writeReuseTestFile(t, dir, "candidate.json", reuseBaseline100)
		code, stdout, stderr := runReuseCheck(t, baseline, candidate)
		if code != exitOK || stderr != "" {
			t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
		}
		decision := decodeReuseTestJSON(t, stdout)
		if !decision.OK || decision.Status != "compatible" {
			t.Fatalf("unexpected decision: %+v", decision)
		}
		if decision.Dataset != "synthetic-area-counts" || decision.ConsumerVersion != version ||
			decision.BaselineVersion != "1.0.0" || decision.CandidateVersion != "1.0.0" {
			t.Fatalf("unexpected identity fields: %+v", decision)
		}
		if decision.BaselineSHA256 != reuseSHA256ForTest(reuseBaseline100) || decision.CandidateSHA256 != reuseSHA256ForTest(reuseBaseline100) {
			t.Fatalf("unexpected digests: %+v", decision)
		}
		if len(decision.MissingRequired) != 0 || len(decision.TypeChanged) != 0 {
			t.Fatalf("unexpected declaration failures: %+v", decision)
		}
		want := []map[string]any{{"area": "A", "count": json.Number("17")}}
		if !reflect.DeepEqual(decision.Projection, want) {
			t.Fatalf("projection=%#v want %#v", decision.Projection, want)
		}
	})

	t.Run("A optional addition projects actual candidate values", func(t *testing.T) {
		dir := t.TempDir()
		baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
		candidateBody := reuseCandidate110 + "\n"
		candidate := writeReuseTestFile(t, dir, "candidate.json", candidateBody)
		code, stdout, stderr := runReuseCheck(t, baseline, candidate)
		if code != exitOK || stderr != "" {
			t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
		}
		if strings.Contains(stdout, `"unit"`) || strings.Contains(stdout, "shops") {
			t.Fatalf("projection leaked optional candidate field: %s", stdout)
		}
		decision := decodeReuseTestJSON(t, stdout)
		if !decision.OK || decision.Status != "compatible" || decision.CandidateVersion != "1.1.0" {
			t.Fatalf("unexpected decision: %+v", decision)
		}
		if decision.BaselineSHA256 != reuseSHA256ForTest(reuseBaseline100) || decision.CandidateSHA256 != reuseSHA256ForTest(candidateBody) {
			t.Fatalf("digests do not cover raw file bytes: %+v", decision)
		}
		want := []map[string]any{{"area": "A", "count": json.Number("23")}}
		if !reflect.DeepEqual(decision.Projection, want) {
			t.Fatalf("projection=%#v want %#v", decision.Projection, want)
		}
	})

	t.Run("multirow order and large integer precision", func(t *testing.T) {
		dir := t.TempDir()
		baselineBody := `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"Z","count":1}]}`
		candidateBody := `{"dataset":"synthetic-area-counts","version":"1.2.0","required":{"area":"string","count":"integer","note":"string"},"optional":{"unit":"string"},"rows":[{"area":"A","count":9007199254740993,"note":"first","unit":"shops"},{"area":"B","count":-2,"note":"second"},{"area":"C","count":0,"note":"third","unit":"items"}]}`
		baseline := writeReuseTestFile(t, dir, "baseline.json", baselineBody)
		candidate := writeReuseTestFile(t, dir, "candidate.json", candidateBody)
		code, stdout, stderr := runReuseCheck(t, baseline, candidate)
		if code != exitOK || stderr != "" {
			t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, `"count": 9007199254740993`) {
			t.Fatalf("projection lost integer precision or candidate row order: %s", stdout)
		}
		decision := decodeReuseTestJSON(t, stdout)
		want := []map[string]any{
			{"area": "A", "count": json.Number("9007199254740993")},
			{"area": "B", "count": json.Number("-2")},
			{"area": "C", "count": json.Number("0")},
		}
		if !reflect.DeepEqual(decision.Projection, want) {
			t.Fatalf("projection=%#v want %#v", decision.Projection, want)
		}
	})

	t.Run("raw byte digests differ with formatting", func(t *testing.T) {
		dir := t.TempDir()
		baselineBody := "{\n  \"dataset\": \"synthetic-area-counts\",\n  \"version\": \"1.0.0\",\n  \"required\": {\"area\": \"string\", \"count\": \"integer\"},\n  \"optional\": {},\n  \"rows\": [{\"area\": \"A\", \"count\": 17}]\n}\n"
		candidateBody := `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":17}]}`
		if baselineBody == candidateBody {
			t.Fatal("fixture formatting must differ")
		}
		baseline := writeReuseTestFile(t, dir, "baseline.json", baselineBody)
		candidate := writeReuseTestFile(t, dir, "candidate.json", candidateBody)
		code, stdout, stderr := runReuseCheck(t, baseline, candidate)
		if code != exitOK || stderr != "" {
			t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
		}
		decision := decodeReuseTestJSON(t, stdout)
		if decision.BaselineSHA256 != reuseSHA256ForTest(baselineBody) || decision.CandidateSHA256 != reuseSHA256ForTest(candidateBody) {
			t.Fatalf("digests must hash exact raw bytes: %+v", decision)
		}
		if decision.BaselineSHA256 == decision.CandidateSHA256 {
			t.Fatalf("expected different raw byte digests: %+v", decision)
		}
	})
}

func TestCatalogCheckReuseIncompatible(t *testing.T) {
	cases := []struct {
		name            string
		baseline        string
		candidate       string
		missingRequired []string
		typeChanged     []string
	}{
		{
			name:            "B removed required declaration",
			baseline:        reuseBaseline100,
			candidate:       reuseCandidate200,
			missingRequired: []string{"count"},
			typeChanged:     []string{},
		},
		{
			name:     "schema alone demo with intact row",
			baseline: reuseBaseline100,
			candidate: `{
  "dataset": "synthetic-area-counts",
  "version": "1.1.0",
  "required": {"area": "string"},
  "optional": {"count": "integer"},
  "rows": [{"area": "A", "count": 17}]
}`,
			missingRequired: []string{"count"},
			typeChanged:     []string{},
		},
		{
			name:            "multiple missing sorted unique",
			baseline:        `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"zeta":"string","alpha":"string","mid":"integer","beta":"string"},"optional":{},"rows":[{"zeta":"z","alpha":"a","mid":1,"beta":"b"}]}`,
			candidate:       `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"alpha":"string","mid":"integer"},"optional":{"zeta":"string"},"rows":[{"alpha":"a","mid":1,"zeta":"z","beta":"b"}]}`,
			missingRequired: []string{"beta", "zeta"},
			typeChanged:     []string{},
		},
		{
			name:            "type changed declaration",
			baseline:        `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":17}]}`,
			candidate:       `{"dataset":"synthetic-area-counts","version":"2.0.0","required":{"area":"string","count":"string"},"optional":{},"rows":[{"area":"A","count":"17"}]}`,
			missingRequired: []string{},
			typeChanged:     []string{"count"},
		},
		{
			name:            "multiple type changed sorted",
			baseline:        `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"c":"integer","a":"integer","b":"string"},"optional":{},"rows":[{"a":1,"b":"x","c":2}]}`,
			candidate:       `{"dataset":"synthetic-area-counts","version":"2.0.0","required":{"c":"integer","a":"string","b":"integer"},"optional":{},"rows":[{"a":"1","b":2,"c":3}]}`,
			missingRequired: []string{},
			typeChanged:     []string{"a", "b"},
		},
		{
			name:            "missing takes precedence over type changed",
			baseline:        `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":17}]}`,
			candidate:       `{"dataset":"synthetic-area-counts","version":"2.0.0","required":{"area":"integer"},"optional":{},"rows":[{"area":1}]}`,
			missingRequired: []string{"count"},
			typeChanged:     []string{},
		},
		{
			name:            "declaration failure precedes invalid candidate rows",
			baseline:        `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":17}]}`,
			candidate:       `{"dataset":"synthetic-area-counts","version":"2.0.0","required":{"area":"string"},"optional":{},"rows":[{"area":null,"count":"not-an-integer"}]}`,
			missingRequired: []string{"count"},
			typeChanged:     []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			baseline := writeReuseTestFile(t, dir, "baseline.json", tc.baseline)
			candidate := writeReuseTestFile(t, dir, "candidate.json", tc.candidate)
			code, stdout, stderr := runReuseCheck(t, baseline, candidate)
			if code != exitIncompatible || stderr != "" {
				t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
			}
			rawMap := reuseDecisionMapForTest(t, stdout)
			if _, ok := rawMap["projection"]; ok {
				t.Fatalf("incompatible result returned projection: %s", stdout)
			}
			if _, ok := rawMap["missing_required"]; !ok {
				t.Fatalf("missing_required field absent: %s", stdout)
			}
			if _, ok := rawMap["type_changed"]; !ok {
				t.Fatalf("type_changed field absent: %s", stdout)
			}
			decision := decodeReuseTestJSON(t, stdout)
			if decision.OK || decision.Status != "incompatible" {
				t.Fatalf("unexpected status: %+v", decision)
			}
			if decision.Dataset != "synthetic-area-counts" || decision.ConsumerVersion != version {
				t.Fatalf("unexpected identity: %+v", decision)
			}
			if decision.BaselineSHA256 != reuseSHA256ForTest(tc.baseline) || decision.CandidateSHA256 != reuseSHA256ForTest(tc.candidate) {
				t.Fatalf("unexpected digests: %+v", decision)
			}
			if !reflect.DeepEqual(decision.MissingRequired, tc.missingRequired) {
				t.Fatalf("missing_required=%#v want %#v", decision.MissingRequired, tc.missingRequired)
			}
			if !reflect.DeepEqual(decision.TypeChanged, tc.typeChanged) {
				t.Fatalf("type_changed=%#v want %#v", decision.TypeChanged, tc.typeChanged)
			}
			if decision.Projection != nil {
				t.Fatalf("projection must be absent: %+v", decision.Projection)
			}
		})
	}
}

func TestCatalogCheckReuseRowValidationIsInputError(t *testing.T) {
	cases := []struct {
		name      string
		baseline  string
		candidate string
	}{
		{
			name:      "row alone missing required",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A"}]}`,
		},
		{
			name:      "row null required",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":null}]}`,
		},
		{
			name:      "row wrong required type string for integer",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":"17"}]}`,
		},
		{
			name:      "row wrong required type integer for string",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":7,"count":17}]}`,
		},
		{
			name:      "row float lexical integer rejected without coercion",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":17.0}]}`,
		},
		{
			name:      "row exponent lexical integer rejected without coercion",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":1e3}]}`,
		},
		{
			name:      "row boolean wrong type",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":true}]}`,
		},
		{
			name:      "row undeclared field",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{"unit":"string"},"rows":[{"area":"A","count":17,"unit":"shops","extra":"x"}]}`,
		},
		{
			name:      "row optional null",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{"unit":"string"},"rows":[{"area":"A","count":17,"unit":null}]}`,
		},
		{
			name:      "row optional wrong type",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{"unit":"string"},"rows":[{"area":"A","count":17,"unit":3}]}`,
		},
		{
			name:      "candidate extra required field missing in row",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer","note":"string"},"optional":{},"rows":[{"area":"A","count":17}]}`,
		},
		{
			name:      "empty row object",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{}]}`,
		},
		{
			name:      "baseline row missing required",
			baseline:  `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A"}]}`,
			candidate: reuseBaseline100,
		},
		{
			name:      "baseline row null required",
			baseline:  `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":null}]}`,
			candidate: reuseBaseline100,
		},
		{
			name:      "baseline row wrong type",
			baseline:  `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":"17"}]}`,
			candidate: reuseBaseline100,
		},
		{
			name:      "baseline row undeclared field",
			baseline:  `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":17,"extra":"x"}]}`,
			candidate: reuseBaseline100,
		},
		{
			name:      "baseline optional null",
			baseline:  `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string"},"optional":{"count":"integer"},"rows":[{"area":"A","count":null}]}`,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string"},"optional":{"count":"integer"},"rows":[{"area":"A","count":17}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			baseline := writeReuseTestFile(t, dir, "baseline.json", tc.baseline)
			candidate := writeReuseTestFile(t, dir, "candidate.json", tc.candidate)
			code, stdout, stderr := runReuseCheck(t, baseline, candidate)
			if code != exitRequest || stderr != "" {
				t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
			}
			raw := reuseDecisionMapForTest(t, stdout)
			if raw["ok"] != false || raw["error"] != "invalid_input" {
				t.Fatalf("unexpected input error envelope: %s", stdout)
			}
			if _, ok := raw["status"]; ok {
				t.Fatalf("row validation must not return an incompatibility decision: %s", stdout)
			}
			if _, ok := raw["projection"]; ok {
				t.Fatalf("input error must not return projection: %s", stdout)
			}
		})
	}
}

func TestCatalogCheckReuseMalformedInputs(t *testing.T) {
	cases := []struct {
		name      string
		baseline  string
		candidate string
	}{
		{"malformed baseline JSON", `{`, reuseBaseline100},
		{"malformed candidate JSON", reuseBaseline100, `{"dataset":`},
		{"empty baseline", ``, reuseBaseline100},
		{"empty candidate", reuseBaseline100, ``},
		{"non-object top-level", `[]`, reuseBaseline100},
		{"trailing JSON", reuseBaseline100 + ` {}`, reuseBaseline100},
		{"duplicate top-level key", strings.Replace(reuseBaseline100, `"version": "1.0.0",`, `"version": "1.0.0", "version": "1.0.1",`, 1), reuseBaseline100},
		{"duplicate required key", strings.Replace(reuseBaseline100, `"area": "string"`, `"area": "string", "area": "integer"`, 1), reuseBaseline100},
		{"duplicate row key", reuseBaseline100, strings.Replace(reuseBaseline100, `"area": "A"`, `"area": "A", "area": "B"`, 1)},
		{"extra top-level field", reuseBaseline100, strings.Replace(reuseBaseline100, `"rows":`, `"extra": true, "rows":`, 1)},
		{"missing rows field", reuseBaseline100, `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string"},"optional":{}}`},
		{"missing required field in file", `{"dataset":"synthetic-area-counts","version":"1.0.0","optional":{},"rows":[{"area":"A"}]}`, reuseBaseline100},
		{"empty rows baseline", strings.Replace(reuseBaseline100, `[{"area": "A", "count": 17}]`, `[]`, 1), reuseBaseline100},
		{"empty rows candidate", reuseBaseline100, strings.Replace(reuseBaseline100, `[{"area": "A", "count": 17}]`, `[]`, 1)},
		{"row not object", reuseBaseline100, `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string"},"optional":{},"rows":["A"]}`},
		{"empty required map baseline", `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{},"optional":{},"rows":[{"area":"A"}]}`, reuseBaseline100},
		{"empty required map candidate", reuseBaseline100, `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{},"optional":{},"rows":[{"area":"A","count":17}]}`},
		{"required not object", `{"dataset":"synthetic-area-counts","version":"1.0.0","required":["area"],"optional":{},"rows":[{"area":"A"}]}`, reuseBaseline100},
		{"unsupported declared type number", `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"count":"number"},"optional":{},"rows":[{"count":17}]}`, reuseBaseline100},
		{"unsupported declared type boolean", reuseBaseline100, `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{"unit":"boolean"},"rows":[{"area":"A","count":17}]}`},
		{"empty field name in required", `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"":"string"},"optional":{},"rows":[{"": "A"}]}`, reuseBaseline100},
		{"empty field name in optional", `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string"},"optional":{"":"string"},"rows":[{"area":"A"}]}`, reuseBaseline100},
		{"overlapping required optional", `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string"},"optional":{"area":"string"},"rows":[{"area":"A"}]}`, reuseBaseline100},
		{"dataset mismatch", reuseBaseline100, `{"dataset":"other-dataset","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":17}]}`},
		{"invalid dataset pattern", `{"dataset":"Synthetic_Area","version":"1.0.0","required":{"area":"string"},"optional":{},"rows":[{"area":"A"}]}`, reuseBaseline100},
		{"invalid version pattern", `{"dataset":"synthetic-area-counts","version":"1.0","required":{"area":"string"},"optional":{},"rows":[{"area":"A"}]}`, reuseBaseline100},
		{"invalid UTF-8", "{\"dataset\":\"synthetic-area-counts\",\"version\":\"1.0.0\",\"required\":{\"area\":\"string\"},\"optional\":{},\"rows\":[{\"area\":\"\xff\"}]}", reuseBaseline100},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			baseline := writeReuseTestFile(t, dir, "baseline.json", tc.baseline)
			candidate := writeReuseTestFile(t, dir, "candidate.json", tc.candidate)
			code, stdout, stderr := runReuseCheck(t, baseline, candidate)
			if code != exitRequest || stderr != "" {
				t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
			}
			raw := reuseDecisionMapForTest(t, stdout)
			if raw["ok"] != false || raw["error"] != "invalid_input" {
				t.Fatalf("unexpected invalid input envelope: %s", stdout)
			}
			if _, ok := raw["status"]; ok {
				t.Fatalf("malformed input must not return a decision: %s", stdout)
			}
		})
	}

	t.Run("missing file", func(t *testing.T) {
		dir := t.TempDir()
		baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
		code, stdout, stderr := runReuseCheck(t, baseline, filepath.Join(dir, "absent.json"))
		if code != exitRequest || stderr != "" {
			t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
		}
		raw := reuseDecisionMapForTest(t, stdout)
		if raw["ok"] != false || raw["error"] != "invalid_input" {
			t.Fatalf("unexpected missing file envelope: %s", stdout)
		}
	})

	t.Run("directory input", func(t *testing.T) {
		dir := t.TempDir()
		code, stdout, stderr := runReuseCheck(t, dir, dir)
		if code != exitRequest || stderr != "" {
			t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
		}
	})

	t.Run("duplicate json object key inside baseline rows is rejected even with identical values", func(t *testing.T) {
		dir := t.TempDir()
		baseline := writeReuseTestFile(t, dir, "baseline.json", `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string"},"optional":{},"rows":[{"area":"A","area":"A"}]}`)
		candidate := writeReuseTestFile(t, dir, "candidate.json", `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string"},"optional":{},"rows":[{"area":"A"}]}`)
		code, stdout, stderr := runReuseCheck(t, baseline, candidate)
		if code != exitRequest || stderr != "" || !strings.Contains(stdout, "duplicate") {
			t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
		}
	})
}

func TestCatalogCheckReuseUsageAndHelp(t *testing.T) {
	t.Run("usage errors exit 1", func(t *testing.T) {
		dir := t.TempDir()
		baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
		candidate := writeReuseTestFile(t, dir, "candidate.json", reuseCandidate110)
		cases := [][]string{
			{"catalog", "check-reuse"},
			{"catalog", "check-reuse", "--baseline", baseline},
			{"catalog", "check-reuse", "--candidate", candidate},
			{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, "extra"},
			{"catalog", "check-reuse", "--baseline", baseline, "--baseline", baseline, "--candidate", candidate},
			{"catalog", "check-reuse", "--baseline", "--candidate", candidate},
			{"catalog", "check-reuse", "--baseline", baseline, "--candidate"},
			{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, "--unknown"},
		}
		for _, args := range cases {
			code, stdout, stderr := runTest(args, fakeEnv{}, nil)
			if code != exitUsage || stdout != "" || !strings.Contains(stderr, "check-reuse") {
				t.Fatalf("args=%v code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
			}
		}
	})

	t.Run("help catalog check-reuse and help all", func(t *testing.T) {
		for _, args := range [][]string{{"help", "catalog", "check-reuse"}, {"catalog", "check-reuse", "--help"}} {
			code, stdout, stderr := runTest(args, fakeEnv{}, nil)
			if code != exitOK || stderr != "" {
				t.Fatalf("args=%v code=%d stderr=%s", args, code, stderr)
			}
			for _, want := range []string{"datapan catalog check-reuse --baseline FILE --candidate FILE [--json]", "missing_required", "type_changed"} {
				if !strings.Contains(stdout, want) {
					t.Fatalf("args=%v missing %q in help:\n%s", args, want, stdout)
				}
			}
		}
		code, stdout, stderr := runTest([]string{"help", "all"}, fakeEnv{}, nil)
		if code != exitOK || stderr != "" || !strings.Contains(stdout, "datapan catalog check-reuse --baseline FILE --candidate FILE [--json]") {
			t.Fatalf("code=%d stderr=%s missing check-reuse in help all", code, stderr)
		}
	})
}

func TestCatalogCheckReuseJSONUsageErrors(t *testing.T) {
	dir := t.TempDir()
	baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
	candidate := writeReuseTestFile(t, dir, "candidate.json", reuseCandidate110)
	const marker = "SYNTHETIC_USAGE_ARGUMENT_MARKER"
	cases := []struct {
		name string
		args []string
	}{
		{"missing both fields", []string{"catalog", "check-reuse", "--json"}},
		{"missing baseline", []string{"catalog", "check-reuse", "--candidate", candidate, "--json"}},
		{"missing candidate", []string{"catalog", "check-reuse", "--baseline", baseline, "--json"}},
		{"duplicate baseline", []string{"catalog", "check-reuse", "--baseline", baseline, "--baseline", baseline, "--candidate", candidate, "--json"}},
		{"duplicate candidate", []string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, "--candidate", candidate, "--json"}},
		{"duplicate value does not echo marker", []string{"catalog", "check-reuse", "--baseline", marker, "--baseline", baseline, "--candidate", candidate, "--json"}},
		{"extra argument", []string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, marker, "--json"}},
		{"unknown option", []string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, "--unknown", marker, "--json"}},
		{"empty baseline value", []string{"catalog", "check-reuse", "--baseline", "", "--candidate", candidate, "--json"}},
		{"empty candidate inline", []string{"catalog", "check-reuse", "--baseline", baseline, "--candidate=", "--json"}},
		{"baseline no value before json", []string{"catalog", "check-reuse", "--candidate", candidate, "--baseline", "--json"}},
		{"candidate no value before json", []string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", "--json"}},
		{"baseline consumes candidate flag", []string{"catalog", "check-reuse", "--baseline", "--candidate", candidate, "--json"}},
		{"json before command", []string{"--json", "catalog", "check-reuse"}},
		{"json after catalog", []string{"catalog", "--json", "check-reuse"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runTest(tc.args, fakeEnv{}, nil)
			if code != exitUsage || stderr != "" {
				t.Fatalf("args=%v code=%d stdout=%q stderr=%q", tc.args, code, stdout, stderr)
			}
			if strings.Contains(stdout, marker) || strings.Contains(stderr, marker) {
				t.Fatalf("usage error echoed caller argument: stdout=%q stderr=%q", stdout, stderr)
			}
			var raw map[string]any
			if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
				t.Fatalf("stdout is not exactly one JSON object: %v\n%s", err, stdout)
			}
			if len(raw) != 3 || raw["ok"] != false || raw["error"] != "usage_error" || raw["message"] != reuseCheckUsage {
				t.Fatalf("unexpected usage error JSON: %#v", raw)
			}
		})
	}
}

func TestCatalogCheckReuseJSONUsageWriteFailureReturns4(t *testing.T) {
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("/dev/full unavailable: %v", err)
	}
	defer full.Close()
	dir := t.TempDir()
	baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
	candidate := writeReuseTestFile(t, dir, "candidate.json", reuseCandidate110)
	for _, args := range [][]string{
		{"catalog", "check-reuse", "--json"},
		{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, "extra", "--json"},
		{"catalog", "check-reuse", "--baseline", baseline, "--baseline", baseline, "--candidate", candidate, "--json"},
	} {
		var stderr bytes.Buffer
		code := Run(args, full, &stderr, fakeEnv{}, nil)
		if code != exitRequest {
			t.Fatalf("args=%v code=%d want=%d stderr=%s", args, code, exitRequest, stderr.String())
		}
	}
}

func TestCatalogCheckReuseHumanUsagePreserved(t *testing.T) {
	dir := t.TempDir()
	baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
	candidate := writeReuseTestFile(t, dir, "candidate.json", reuseCandidate110)
	const marker = "SYNTHETIC_HUMAN_USAGE_MARKER"
	cases := []struct {
		name   string
		args   []string
		stderr string
	}{
		{"missing value keeps diagnostic", []string{"catalog", "check-reuse", "--baseline", baseline, "--candidate"}, "--candidate requires a value\n" + reuseCheckUsage + "\n"},
		{"missing both fields", []string{"catalog", "check-reuse"}, reuseCheckUsage + "\n"},
		{"duplicate flag", []string{"catalog", "check-reuse", "--baseline", baseline, "--baseline", baseline, "--candidate", candidate}, reuseCheckUsage + "\n"},
		{"extra argument", []string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, marker}, reuseCheckUsage + "\n"},
		{"empty value", []string{"catalog", "check-reuse", "--baseline", "", "--candidate", candidate}, reuseCheckUsage + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runTest(tc.args, fakeEnv{}, nil)
			if code != exitUsage || stdout != "" || stderr != tc.stderr {
				t.Fatalf("args=%v code=%d stdout=%q stderr=%q want stderr=%q", tc.args, code, stdout, stderr, tc.stderr)
			}
			if strings.Contains(stdout, marker) || strings.Contains(stderr, marker) {
				t.Fatalf("usage error echoed caller argument: stdout=%q stderr=%q", stdout, stderr)
			}
		})
	}
}

func TestCatalogCheckReuseRejectsUnpairedSurrogateEscapes(t *testing.T) {
	reject := []struct {
		name      string
		baseline  string
		candidate string
	}{
		{
			name:      "unpaired high surrogate in candidate value",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"\uD800","count":17}]}`,
		},
		{
			name:      "unpaired low surrogate in candidate value",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A\uDC00","count":17}]}`,
		},
		{
			name:      "high surrogate followed by non-low escape",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"\uD83D\u0041","count":17}]}`,
		},
		{
			name:      "high surrogate at end of string",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"\uD83D","count":17}]}`,
		},
		{
			name:      "unpaired high surrogate in required key",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area\uD800":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":17}]}`,
		},
		{
			name:      "unpaired low surrogate in baseline value",
			baseline:  `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A\uDC00","count":17}]}`,
			candidate: reuseBaseline100,
		},
	}
	for _, tc := range reject {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			baseline := writeReuseTestFile(t, dir, "baseline.json", tc.baseline)
			candidate := writeReuseTestFile(t, dir, "candidate.json", tc.candidate)
			code, stdout, stderr := runReuseCheck(t, baseline, candidate)
			if code != exitRequest || stderr != "" {
				t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
			}
			raw := reuseDecisionMapForTest(t, stdout)
			if raw["ok"] != false || raw["error"] != "invalid_input" {
				t.Fatalf("unexpected surrogate rejection envelope: %s", stdout)
			}
			message, _ := raw["message"].(string)
			if !strings.Contains(message, "surrogate") {
				t.Fatalf("expected deterministic surrogate diagnostic, got %q", message)
			}
		})
	}

	t.Run("valid surrogate pair and escaped literal backslash are preserved", func(t *testing.T) {
		dir := t.TempDir()
		baselineBody := `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"emoji\uD83D\uDE00":"string"},"optional":{},"rows":[{"emoji\uD83D\uDE00":"A"}]}`
		candidateBody := `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"emoji\uD83D\uDE00":"string"},"optional":{},"rows":[{"emoji\uD83D\uDE00":"\uD83D\uDE00"}]}`
		baseline := writeReuseTestFile(t, dir, "baseline.json", baselineBody)
		candidate := writeReuseTestFile(t, dir, "candidate.json", candidateBody)
		code, stdout, stderr := runReuseCheck(t, baseline, candidate)
		if code != exitOK || stderr != "" {
			t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
		}
		decision := decodeReuseTestJSON(t, stdout)
		projection := decision.Projection[0]
		if projection["emoji😀"] != "😀" {
			t.Fatalf("valid surrogate pair was not preserved: %#v", projection)
		}

		literalBaselineBody := `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":1}]}`
		literalCandidateBody := `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"\\uD800","count":17}]}`
		literalBaseline := writeReuseTestFile(t, dir, "literal-baseline.json", literalBaselineBody)
		literalCandidate := writeReuseTestFile(t, dir, "literal-candidate.json", literalCandidateBody)
		code, stdout, stderr = runReuseCheck(t, literalBaseline, literalCandidate)
		if code != exitOK || stderr != "" {
			t.Fatalf("escaped literal backslash rejected: code=%d stderr=%s stdout=%s", code, stderr, stdout)
		}
		decision = decodeReuseTestJSON(t, stdout)
		if decision.Projection[0]["area"] != `\uD800` {
			t.Fatalf("escaped literal backslash changed: %#v", decision.Projection[0])
		}
	})
}

func TestCatalogCheckReuseFailedHumanWriteReturns4(t *testing.T) {
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("/dev/full unavailable: %v", err)
	}
	defer full.Close()
	dir := t.TempDir()
	baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
	candidates := map[string]string{
		"compatible":   writeReuseTestFile(t, dir, "compatible.json", reuseCandidate110),
		"incompatible": writeReuseTestFile(t, dir, "incompatible.json", reuseCandidate200),
	}
	for name, candidate := range candidates {
		t.Run(name, func(t *testing.T) {
			var stderr bytes.Buffer
			code := Run([]string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate}, full, &stderr, fakeEnv{}, nil)
			if code != exitRequest {
				t.Fatalf("code=%d stderr=%s", code, stderr.String())
			}
		})
	}
}

func TestCatalogCheckReuseSanitizesDiagnostics(t *testing.T) {
	const marker = "SYNTHETIC_TRAILING_MARKER"
	cases := []struct {
		name      string
		baseline  string
		candidate string
		trailing  bool
	}{
		{
			name:      "quoted trailing token",
			baseline:  reuseBaseline100,
			candidate: reuseCandidate110 + ` "` + marker + `"`,
			trailing:  true,
		},
		{
			name:      "unquoted trailing token",
			baseline:  reuseBaseline100,
			candidate: reuseCandidate110 + ` ` + marker,
			trailing:  true,
		},
		{
			name:      "trailing token in baseline",
			baseline:  reuseBaseline100 + ` "` + marker + `"`,
			candidate: reuseCandidate110,
			trailing:  true,
		},
		{
			name:      "malformed candidate containing marker",
			baseline:  reuseBaseline100,
			candidate: `{"dataset": ` + marker + `}`,
		},
		{
			name:      "unexpected top-level field marker",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[{"area":"A","count":17}],"` + marker + `":true}`,
		},
		{
			name:      "undeclared row field marker",
			baseline:  reuseBaseline100,
			candidate: `{"dataset":"synthetic-area-counts","version":"1.1.0","required":{"area":"string","count":"integer"},"optional":{"unit":"string"},"rows":[{"area":"A","count":17,"unit":"shops","` + marker + `":"x"}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			baseline := writeReuseTestFile(t, dir, "baseline.json", tc.baseline)
			candidate := writeReuseTestFile(t, dir, "candidate.json", tc.candidate)
			var first string
			for attempt := 0; attempt < 2; attempt++ {
				code, stdout, stderr := runReuseCheck(t, baseline, candidate)
				if code != exitRequest || stderr != "" {
					t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
				}
				if strings.Contains(stdout, marker) || strings.Contains(stderr, marker) {
					t.Fatalf("diagnostic echoed input marker: %s", stdout)
				}
				raw := reuseDecisionMapForTest(t, stdout)
				if raw["ok"] != false || raw["error"] != "invalid_input" {
					t.Fatalf("unexpected diagnostic envelope: %s", stdout)
				}
				message, _ := raw["message"].(string)
				for _, forbidden := range []string{marker, "invalid character", "looking for", "unexpected EOF", "unexpected end of JSON"} {
					if strings.Contains(message, forbidden) {
						t.Fatalf("diagnostic echoed raw input or decoder detail %q: %q", forbidden, message)
					}
				}
				if tc.trailing && !strings.Contains(message, "trailing JSON") {
					t.Fatalf("expected deterministic trailing diagnostic, got %q", message)
				}
				if attempt == 0 {
					first = stdout
				} else if stdout != first {
					t.Fatalf("diagnostic was not deterministic:\nfirst=%s\nsecond=%s", first, stdout)
				}
			}
		})
	}
}

func TestCatalogCheckReuseNodeBudget(t *testing.T) {
	var body strings.Builder
	body.WriteString(`{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"area":"string","count":"integer"},"optional":{},"rows":[`)
	for i := 0; i < 20000; i++ {
		if i > 0 {
			body.WriteByte(',')
		}
		body.WriteString(`{"area":"A","count":1}`)
	}
	body.WriteString(`]}`)
	dir := t.TempDir()
	baseline := writeReuseTestFile(t, dir, "baseline.json", body.String())
	candidate := writeReuseTestFile(t, dir, "candidate.json", reuseCandidate110)
	code, stdout, stderr := runReuseCheck(t, baseline, candidate)
	if code != exitRequest || stderr != "" {
		t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
	}
	raw := reuseDecisionMapForTest(t, stdout)
	if raw["ok"] != false || raw["error"] != "invalid_input" {
		t.Fatalf("unexpected node budget envelope: %s", stdout)
	}
	message, _ := raw["message"].(string)
	if !strings.Contains(message, "node budget") {
		t.Fatalf("expected explicit node budget diagnostic, got %q", message)
	}
}

func TestCatalogCheckReuseHumanEscapesUnsafeFieldNames(t *testing.T) {
	dir := t.TempDir()
	baselineBody := `{"dataset":"synthetic-area-counts","version":"1.0.0","required":{"safe":"string","bad\nname":"string","ansi\u001b[31mred":"string"},"optional":{},"rows":[{"safe":"A","bad\nname":"x","ansi\u001b[31mred":"y"}]}`
	candidateBody := `{"dataset":"synthetic-area-counts","version":"2.0.0","required":{"safe":"string"},"optional":{},"rows":[{"safe":"A"}]}`
	baseline := writeReuseTestFile(t, dir, "baseline.json", baselineBody)
	candidate := writeReuseTestFile(t, dir, "candidate.json", candidateBody)
	code, stdout, stderr := runTest([]string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate}, fakeEnv{}, nil)
	if code != exitIncompatible || stderr != "" {
		t.Fatalf("code=%d stderr=%s stdout=%s", code, stderr, stdout)
	}
	if strings.Contains(stdout, "\x1b") || strings.Contains(stdout, "bad\nname") {
		t.Fatalf("human output contains unescaped control character or newline field name: %q", stdout)
	}
	if !strings.Contains(stdout, `bad\nname`) || !strings.Contains(stdout, "ansi") || !strings.Contains(stdout, "31mred") {
		t.Fatalf("expected escaped field names in human output: %q", stdout)
	}
}

func TestCatalogCheckReuseIgnoresRegistryEnvironment(t *testing.T) {
	dir := t.TempDir()
	baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
	candidate := writeReuseTestFile(t, dir, "candidate.json", reuseCandidate110)
	missingRegistry := filepath.Join(dir, "missing-registry.json")
	env := fakeEnv{"DATAPAN_REGISTRY_PATH": missingRegistry}

	cases := []struct {
		name string
		args []string
		json bool
	}{
		{"json at end", []string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, "--json"}, true},
		{"json before command", []string{"--json", "catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate}, true},
		{"json after catalog", []string{"catalog", "--json", "check-reuse", "--baseline", baseline, "--candidate", candidate}, true},
		{"human output", []string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runTest(tc.args, env, nil)
			if code != exitOK || stderr != "" {
				t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr, stdout)
			}
			if tc.json {
				decision := decodeReuseTestJSON(t, stdout)
				if !decision.OK || decision.Status != "compatible" {
					t.Fatalf("unexpected decision: %+v", decision)
				}
				return
			}
			if !strings.Contains(stdout, "Reuse check: compatible") {
				t.Fatalf("unexpected human output: %q", stdout)
			}
		})
	}
	if _, err := os.Stat(missingRegistry); !os.IsNotExist(err) {
		t.Fatalf("check-reuse touched DATAPAN_REGISTRY_PATH: %v", err)
	}

	t.Run("other commands still load registry", func(t *testing.T) {
		code, stdout, stderr := runTest([]string{"search", "A", "--json"}, env, nil)
		if code != exitUsage || stdout != "" || !strings.Contains(stderr, "failed to load registry") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

func TestCatalogCheckReuseHelpIgnoresRegistryEnvironment(t *testing.T) {
	missingRegistry := filepath.Join(t.TempDir(), "missing-registry.json")
	env := fakeEnv{"DATAPAN_REGISTRY_PATH": missingRegistry}
	for _, args := range [][]string{
		{"help", "catalog", "check-reuse"},
		{"catalog", "check-reuse", "--help"},
		{"catalog", "--help", "check-reuse"},
	} {
		code, stdout, stderr := runTest(args, env, nil)
		if code != exitOK || stderr != "" {
			t.Fatalf("args=%v code=%d stderr=%q stdout=%q", args, code, stderr, stdout)
		}
		for _, want := range []string{"datapan catalog check-reuse --baseline FILE --candidate FILE [--json]", "missing_required", "type_changed"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("args=%v missing %q in help:\n%s", args, want, stdout)
			}
		}
	}
}

func TestCatalogCheckReuseIgnoresDotEnv(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("DATAPAN_REGISTRY_PATH", "")
	if err := os.Unsetenv("DATAPAN_REGISTRY_PATH"); err != nil {
		t.Fatal(err)
	}
	missingRegistry := filepath.Join(dir, "missing-registry.json")
	if err := os.WriteFile(".env", []byte("DATAPAN_REGISTRY_PATH="+missingRegistry+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
	candidate := writeReuseTestFile(t, dir, "candidate.json", reuseCandidate110)

	var stdout, stderr bytes.Buffer
	code := Run([]string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, "--json"}, &stdout, &stderr, RealEnv{}, nil)
	if code != exitOK || stderr.Len() != 0 {
		t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	decision := decodeReuseTestJSON(t, stdout.String())
	if !decision.OK || decision.Status != "compatible" {
		t.Fatalf("unexpected decision: %+v", decision)
	}
	if _, err := os.Stat(missingRegistry); !os.IsNotExist(err) {
		t.Fatalf("check-reuse touched dotenv registry path: %v", err)
	}
}

func TestCatalogCheckReuseDoesNotRecoverRegistryInstallTransaction(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(".datapan", 0o700); err != nil {
		t.Fatal(err)
	}
	transaction := []byte(`{"schema_version":"datapan.registry-install-transaction.v1"`)
	transactionPath := filepath.Join(dir, ".datapan", "registry-install.transaction.json")
	if err := os.WriteFile(transactionPath, transaction, 0o600); err != nil {
		t.Fatal(err)
	}
	baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
	candidate := writeReuseTestFile(t, dir, "candidate.json", reuseCandidate110)
	missingRegistry := filepath.Join(dir, "missing-registry.json")
	env := fakeEnv{"DATAPAN_REGISTRY_PATH": missingRegistry}

	code, stdout, stderr := runTest([]string{"catalog", "check-reuse", "--baseline", baseline, "--candidate", candidate, "--json"}, env, nil)
	if code != exitOK || stderr != "" {
		t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	decision := decodeReuseTestJSON(t, stdout)
	if !decision.OK || decision.Status != "compatible" {
		t.Fatalf("unexpected decision: %+v", decision)
	}
	after, err := os.ReadFile(transactionPath)
	if err != nil || !bytes.Equal(after, transaction) {
		t.Fatalf("install transaction was modified: err=%v body=%q", err, after)
	}
}

func reuseCandidateWithNestedContainers(t *testing.T, containers int, scalarTail bool) string {
	t.Helper()
	nestedArrays := containers - 3 // root object, rows array, row object
	if nestedArrays < 1 {
		t.Fatalf("container count %d must exceed the three structural containers", containers)
	}
	var value strings.Builder
	for i := 0; i < nestedArrays; i++ {
		value.WriteByte('[')
	}
	if scalarTail {
		value.WriteString(`"A"`)
	}
	for i := 0; i < nestedArrays; i++ {
		value.WriteByte(']')
	}
	return fmt.Sprintf(`{"dataset":"synthetic-area-counts","version":"2.0.0","required":{"area":"string"},"optional":{},"rows":[{"area":%s}]}`, value.String())
}

func TestCatalogCheckReuseContainerDepthLimit(t *testing.T) {
	cases := []struct {
		name       string
		containers int
		scalarTail bool
		wantCode   int
	}{
		{"16 containers ending empty array", 16, false, exitIncompatible},
		{"16 containers scalar at depth 16", 16, true, exitIncompatible},
		{"17 containers ending empty array rejected", 17, false, exitRequest},
		{"17 containers ending nonempty array rejected", 17, true, exitRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			baseline := writeReuseTestFile(t, dir, "baseline.json", reuseBaseline100)
			candidate := writeReuseTestFile(t, dir, "candidate.json", reuseCandidateWithNestedContainers(t, tc.containers, tc.scalarTail))
			code, stdout, stderr := runReuseCheck(t, baseline, candidate)
			if code != tc.wantCode || stderr != "" {
				t.Fatalf("code=%d want=%d stderr=%q stdout=%s", code, tc.wantCode, stderr, stdout)
			}
			raw := reuseDecisionMapForTest(t, stdout)
			if tc.wantCode == exitRequest {
				if raw["ok"] != false || raw["error"] != "invalid_input" {
					t.Fatalf("unexpected invalid input envelope: %s", stdout)
				}
				if _, ok := raw["status"]; ok {
					t.Fatalf("over-depth input must not return a decision: %s", stdout)
				}
				message, _ := raw["message"].(string)
				if !strings.Contains(message, "nesting exceeds limit") {
					t.Fatalf("expected nesting limit diagnostic, got %q", message)
				}
				return
			}
			decision := decodeReuseTestJSON(t, stdout)
			if decision.OK || decision.Status != "incompatible" || !reflect.DeepEqual(decision.MissingRequired, []string{"count"}) {
				t.Fatalf("unexpected decision: %+v", decision)
			}
		})
	}
}
