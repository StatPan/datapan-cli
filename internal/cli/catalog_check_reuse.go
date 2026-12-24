package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// reuseInputMaxBytes bounds each local dataset reuse file read for comparison.
const reuseInputMaxBytes int64 = 16 << 20

const reuseJSONMaxDepth = 16

const reuseCheckUsage = "usage: datapan catalog check-reuse --baseline FILE --candidate FILE [--json]"

var (
	reuseDatasetNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	reuseVersionPattern     = regexp.MustCompile(`^[0-9]+[.][0-9]+[.][0-9]+$`)
	reuseIntegerPattern     = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)
)

type reuseInput struct {
	dataset  string
	version  string
	required map[string]string
	optional map[string]string
	rows     []map[string]any
	sha256   string
}

type reuseDecision struct {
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
	Projection       []map[string]any `json:"projection,omitempty"`
}

func (a app) catalogCheckReuse(args []string, jsonOut bool) int {
	if reuseFlagCount(args, "--baseline") != 1 || reuseFlagCount(args, "--candidate") != 1 {
		return a.fail(exitUsage, "%s", reuseCheckUsage)
	}
	baselinePath, args, err := consumeString(args, "--baseline", "")
	if err != nil {
		return a.fail(exitUsage, "%v\n%s", err, reuseCheckUsage)
	}
	candidatePath, args, err := consumeString(args, "--candidate", "")
	if err != nil {
		return a.fail(exitUsage, "%v\n%s", err, reuseCheckUsage)
	}
	if baselinePath == "" || candidatePath == "" || len(args) != 0 {
		return a.fail(exitUsage, "%s", reuseCheckUsage)
	}

	baselineData, err := readBoundedFile(baselinePath, reuseInputMaxBytes)
	if err != nil {
		return a.reuseInvalidInput(jsonOut, fmt.Sprintf("baseline %q is unreadable or exceeds the bounded input limit", baselinePath))
	}
	candidateData, err := readBoundedFile(candidatePath, reuseInputMaxBytes)
	if err != nil {
		return a.reuseInvalidInput(jsonOut, fmt.Sprintf("candidate %q is unreadable or exceeds the bounded input limit", candidatePath))
	}
	baseline, err := parseReuseInput(baselineData, "baseline")
	if err != nil {
		return a.reuseInvalidInput(jsonOut, err.Error())
	}
	baseline.sha256 = fmt.Sprintf("%x", sha256.Sum256(baselineData))
	candidate, err := parseReuseInput(candidateData, "candidate")
	if err != nil {
		return a.reuseInvalidInput(jsonOut, err.Error())
	}
	candidate.sha256 = fmt.Sprintf("%x", sha256.Sum256(candidateData))
	if baseline.dataset != candidate.dataset {
		return a.reuseInvalidInput(jsonOut, fmt.Sprintf("dataset mismatch: baseline %q != candidate %q", baseline.dataset, candidate.dataset))
	}
	if err := validateReuseRows(baseline, "baseline"); err != nil {
		return a.reuseInvalidInput(jsonOut, err.Error())
	}

	missingRequired := make([]string, 0)
	typeChanged := make([]string, 0)
	for _, key := range sortedReuseFieldKeys(baseline.required) {
		candidateType, ok := candidate.required[key]
		if !ok {
			missingRequired = append(missingRequired, key)
			continue
		}
		if candidateType != baseline.required[key] {
			typeChanged = append(typeChanged, key)
		}
	}
	decision := reuseDecision{
		OK:               false,
		Status:           "incompatible",
		Dataset:          baseline.dataset,
		ConsumerVersion:  version,
		BaselineVersion:  baseline.version,
		CandidateVersion: candidate.version,
		BaselineSHA256:   baseline.sha256,
		CandidateSHA256:  candidate.sha256,
		MissingRequired:  missingRequired,
		TypeChanged:      make([]string, 0),
	}
	// A missing declaration takes precedence over type drift and row data.
	if len(missingRequired) == 0 {
		decision.TypeChanged = typeChanged
	}
	if len(missingRequired) > 0 || len(typeChanged) > 0 {
		if !jsonOut {
			return a.printReuseDecision(decision, exitIncompatible)
		}
		return a.writeReuseDecision(decision, exitIncompatible)
	}

	if err := validateReuseRows(candidate, "candidate"); err != nil {
		return a.reuseInvalidInput(jsonOut, err.Error())
	}
	projection := make([]map[string]any, 0, len(candidate.rows))
	for _, row := range candidate.rows {
		projected := make(map[string]any, len(baseline.required))
		for key := range baseline.required {
			projected[key] = row[key]
		}
		projection = append(projection, projected)
	}
	decision.OK = true
	decision.Status = "compatible"
	decision.Projection = projection
	if !jsonOut {
		return a.printReuseDecision(decision, exitOK)
	}
	return a.writeReuseDecision(decision, exitOK)
}

func reuseFlagCount(args []string, name string) int {
	count := 0
	for _, arg := range args {
		if arg == name || strings.HasPrefix(arg, name+"=") {
			count++
		}
	}
	return count
}

func (a app) reuseInvalidInput(jsonOut bool, message string) int {
	if jsonOut {
		if code := a.writeJSON(map[string]any{
			"ok":      false,
			"error":   "invalid_input",
			"message": message,
		}); code != exitOK {
			return code
		}
		return exitRequest
	}
	return a.fail(exitRequest, "%s", message)
}

func (a app) writeReuseDecision(decision reuseDecision, exitCode int) int {
	if code := a.writeJSON(decision); code != exitOK {
		return code
	}
	return exitCode
}

func (a app) printReuseDecision(decision reuseDecision, exitCode int) int {
	fmt.Fprintf(a.stdout, "Reuse check: %s\n", decision.Status)
	fmt.Fprintf(a.stdout, "  dataset: %s\n", decision.Dataset)
	fmt.Fprintf(a.stdout, "  baseline: %s  candidate: %s\n", decision.BaselineVersion, decision.CandidateVersion)
	if len(decision.MissingRequired) > 0 {
		fmt.Fprintf(a.stdout, "  missing_required: %s\n", strings.Join(decision.MissingRequired, ", "))
	}
	if len(decision.TypeChanged) > 0 {
		fmt.Fprintf(a.stdout, "  type_changed: %s\n", strings.Join(decision.TypeChanged, ", "))
	}
	if decision.Projection != nil {
		data, err := json.Marshal(decision.Projection)
		if err == nil {
			fmt.Fprintf(a.stdout, "  projection: %s\n", data)
		}
	}
	return exitCode
}

func parseReuseInput(data []byte, side string) (reuseInput, error) {
	value, err := decodeReuseStrictJSON(data)
	if err != nil {
		return reuseInput{}, fmt.Errorf("%s: %w", side, err)
	}
	root, ok := value.(map[string]any)
	if !ok {
		return reuseInput{}, fmt.Errorf("%s: top-level JSON must be an object", side)
	}
	for key := range root {
		switch key {
		case "dataset", "version", "required", "optional", "rows":
		default:
			return reuseInput{}, fmt.Errorf("%s: unexpected top-level field %q", side, key)
		}
	}
	for _, key := range []string{"dataset", "version", "required", "optional", "rows"} {
		if _, ok := root[key]; !ok {
			return reuseInput{}, fmt.Errorf("%s: missing top-level field %q", side, key)
		}
	}
	dataset, ok := root["dataset"].(string)
	if !ok || !reuseDatasetNamePattern.MatchString(dataset) {
		return reuseInput{}, fmt.Errorf("%s: dataset must match %s", side, reuseDatasetNamePattern.String())
	}
	versionText, ok := root["version"].(string)
	if !ok || !reuseVersionPattern.MatchString(versionText) {
		return reuseInput{}, fmt.Errorf("%s: version must match %s", side, reuseVersionPattern.String())
	}
	required, err := parseReuseFieldMap(root["required"], "required", side, true)
	if err != nil {
		return reuseInput{}, err
	}
	optional, err := parseReuseFieldMap(root["optional"], "optional", side, false)
	if err != nil {
		return reuseInput{}, err
	}
	for key := range required {
		if _, ok := optional[key]; ok {
			return reuseInput{}, fmt.Errorf("%s: field %q is declared in both required and optional", side, key)
		}
	}
	rowsValue, ok := root["rows"].([]any)
	if !ok {
		return reuseInput{}, fmt.Errorf("%s: rows must be an array", side)
	}
	if len(rowsValue) == 0 {
		return reuseInput{}, fmt.Errorf("%s: rows must not be empty", side)
	}
	rows := make([]map[string]any, 0, len(rowsValue))
	for i, raw := range rowsValue {
		row, ok := raw.(map[string]any)
		if !ok {
			return reuseInput{}, fmt.Errorf("%s: row %d must be an object", side, i+1)
		}
		rows = append(rows, row)
	}
	return reuseInput{
		dataset:  dataset,
		version:  versionText,
		required: required,
		optional: optional,
		rows:     rows,
	}, nil
}

func parseReuseFieldMap(value any, name, side string, nonEmpty bool) (map[string]string, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: %s must be an object", side, name)
	}
	if nonEmpty && len(object) == 0 {
		return nil, fmt.Errorf("%s: %s must declare at least one field", side, name)
	}
	fields := make(map[string]string, len(object))
	for key, raw := range object {
		if key == "" {
			return nil, fmt.Errorf("%s: %s field names must be nonempty", side, name)
		}
		fieldType, ok := raw.(string)
		if !ok || (fieldType != "string" && fieldType != "integer") {
			return nil, fmt.Errorf("%s: %s field %q must use type string or integer", side, name, key)
		}
		fields[key] = fieldType
	}
	return fields, nil
}

func validateReuseRows(input reuseInput, side string) error {
	requiredKeys := sortedReuseFieldKeys(input.required)
	for i, row := range input.rows {
		keys := make([]string, 0, len(row))
		for key := range row {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			want, ok := input.required[key]
			if !ok {
				want, ok = input.optional[key]
			}
			if !ok {
				return fmt.Errorf("%s: row %d has undeclared field %q", side, i+1, key)
			}
			if !reuseValueMatchesType(row[key], want) {
				return fmt.Errorf("%s: row %d field %q must be %s", side, i+1, key, want)
			}
		}
		for _, key := range requiredKeys {
			if _, ok := row[key]; !ok {
				return fmt.Errorf("%s: row %d is missing required field %q", side, i+1, key)
			}
		}
	}
	return nil
}

func reuseValueMatchesType(value any, want string) bool {
	switch want {
	case "string":
		_, ok := value.(string)
		return ok
	case "integer":
		number, ok := value.(json.Number)
		return ok && reuseIntegerPattern.MatchString(number.String())
	default:
		return false
	}
}

func sortedReuseFieldKeys(fields map[string]string) []string {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func decodeReuseStrictJSON(data []byte) (any, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("JSON input is empty")
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("JSON input is not valid UTF-8")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := decodeReuseJSONValue(decoder, 0)
	if err != nil {
		return nil, err
	}
	if token, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("unexpected trailing JSON token %v", token)
		}
		return nil, fmt.Errorf("trailing JSON data: %w", err)
	}
	return value, nil
}

func decodeReuseJSONValue(decoder *json.Decoder, depth int) (any, error) {
	if depth > reuseJSONMaxDepth {
		return nil, fmt.Errorf("JSON nesting exceeds %d levels", reuseJSONMaxDepth)
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	switch delim {
	case '{':
		object := make(map[string]any)
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyToken.(string)
			if !ok {
				return nil, fmt.Errorf("JSON object field name is invalid")
			}
			if _, exists := object[key]; exists {
				return nil, fmt.Errorf("duplicate JSON object field %q", key)
			}
			value, err := decodeReuseJSONValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			object[key] = value
		}
		closing, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		if closing != json.Delim('}') {
			return nil, fmt.Errorf("JSON object is incomplete")
		}
		return object, nil
	case '[':
		array := make([]any, 0)
		for decoder.More() {
			value, err := decodeReuseJSONValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			array = append(array, value)
		}
		closing, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		if closing != json.Delim(']') {
			return nil, fmt.Errorf("JSON array is incomplete")
		}
		return array, nil
	default:
		return nil, fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}
