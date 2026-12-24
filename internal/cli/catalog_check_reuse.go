package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// reuseInputMaxBytes bounds each local dataset reuse file read for comparison.
const reuseInputMaxBytes int64 = 16 << 20

const reuseJSONMaxDepth = 16

// reuseJSONMaxNodes bounds decoded JSON tokens to prevent amplification from
// compact inputs containing many tiny keys, values, or containers.
const reuseJSONMaxNodes = 65536

const reuseCheckUsage = "usage: datapan catalog check-reuse --baseline FILE --candidate FILE [--json]"

var (
	reuseDatasetNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	reuseVersionPattern     = regexp.MustCompile(`^[0-9]+[.][0-9]+[.][0-9]+$`)
	reuseIntegerPattern     = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

	errReuseEmptyJSON         = errors.New("JSON input is empty")
	errReuseInvalidUTF8       = errors.New("JSON input is not valid UTF-8")
	errReuseMalformedJSON     = errors.New("malformed JSON input")
	errReuseTrailingJSON      = errors.New("trailing JSON data after top-level value")
	errReuseUnpairedSurrogate = errors.New("unpaired Unicode surrogate escape in JSON string")
	errReuseDuplicateKey      = errors.New("duplicate JSON object key")
	errReuseNodeBudget        = errors.New("JSON node budget exceeded")
	errReuseJSONDepth         = errors.New("JSON nesting exceeds limit")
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

type reuseJSONBudget struct {
	remaining int
}

func (b *reuseJSONBudget) spend() error {
	if b.remaining <= 0 {
		return errReuseNodeBudget
	}
	b.remaining--
	return nil
}

func (a app) catalogCheckReuse(args []string, jsonOut bool) int {
	if reuseFlagCount(args, "--baseline") != 1 || reuseFlagCount(args, "--candidate") != 1 {
		return a.reuseUsageFailure(jsonOut, "%s", reuseCheckUsage)
	}
	baselinePath, args, err := consumeString(args, "--baseline", "")
	if err != nil {
		return a.reuseUsageFailure(jsonOut, "%v\n%s", err, reuseCheckUsage)
	}
	candidatePath, args, err := consumeString(args, "--candidate", "")
	if err != nil {
		return a.reuseUsageFailure(jsonOut, "%v\n%s", err, reuseCheckUsage)
	}
	if baselinePath == "" || candidatePath == "" || len(args) != 0 {
		return a.reuseUsageFailure(jsonOut, "%s", reuseCheckUsage)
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
		return a.reuseInvalidInput(jsonOut, "dataset mismatch: baseline and candidate datasets differ")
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
	if len(missingRequired) > 0 {
		return a.emitReuseDecision(decision, exitIncompatible, jsonOut)
	}
	if len(typeChanged) > 0 {
		decision.TypeChanged = typeChanged
		return a.emitReuseDecision(decision, exitIncompatible, jsonOut)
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
	return a.emitReuseDecision(decision, exitOK, jsonOut)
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

func (a app) reuseUsageFailure(jsonOut bool, format string, args ...any) int {
	if jsonOut {
		if code := a.writeJSON(map[string]any{
			"ok":      false,
			"error":   "usage_error",
			"message": reuseCheckUsage,
		}); code != exitOK {
			return code
		}
		return exitUsage
	}
	return a.fail(exitUsage, format, args...)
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

func (a app) emitReuseDecision(decision reuseDecision, exitCode int, jsonOut bool) int {
	if jsonOut {
		if code := a.writeJSON(decision); code != exitOK {
			return code
		}
		return exitCode
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Reuse check: %s\n", decision.Status)
	fmt.Fprintf(&out, "  dataset: %s\n", decision.Dataset)
	fmt.Fprintf(&out, "  baseline: %s  candidate: %s\n", decision.BaselineVersion, decision.CandidateVersion)
	if len(decision.MissingRequired) > 0 {
		fmt.Fprintf(&out, "  missing_required: %s\n", reuseHumanFieldList(decision.MissingRequired))
	}
	if len(decision.TypeChanged) > 0 {
		fmt.Fprintf(&out, "  type_changed: %s\n", reuseHumanFieldList(decision.TypeChanged))
	}
	if decision.Projection != nil {
		data, err := json.Marshal(decision.Projection)
		if err != nil {
			return exitRequest
		}
		fmt.Fprintf(&out, "  projection: %s\n", data)
	}
	if _, err := io.WriteString(a.stdout, out.String()); err != nil {
		return exitRequest
	}
	return exitCode
}

func reuseHumanFieldList(fields []string) string {
	names := make([]string, len(fields))
	for i, field := range fields {
		names[i] = reuseHumanFieldName(field)
	}
	return strings.Join(names, ", ")
}

func reuseHumanFieldName(name string) string {
	if name == "" {
		return strconv.Quote(name)
	}
	for _, r := range name {
		if r == ',' || r == '"' || r == '\\' || unicode.IsSpace(r) || !strconv.IsPrint(r) {
			return strconv.Quote(name)
		}
	}
	return name
}

func parseReuseInput(data []byte, side string) (reuseInput, error) {
	value, err := decodeReuseStrictJSON(data)
	if err != nil {
		return reuseInput{}, fmt.Errorf("%s: %s", side, err.Error())
	}
	root, ok := value.(map[string]any)
	if !ok {
		return reuseInput{}, fmt.Errorf("%s: top-level JSON must be an object", side)
	}
	for _, key := range sortedReuseMapKeys(root) {
		switch key {
		case "dataset", "version", "required", "optional", "rows":
		default:
			return reuseInput{}, fmt.Errorf("%s: unexpected top-level field", side)
		}
	}
	for _, key := range []string{"dataset", "version", "required", "optional", "rows"} {
		if _, ok := root[key]; !ok {
			return reuseInput{}, fmt.Errorf("%s: missing top-level field %q", side, key)
		}
	}
	dataset, ok := root["dataset"].(string)
	if !ok || !reuseDatasetNamePattern.MatchString(dataset) {
		return reuseInput{}, fmt.Errorf("%s: dataset does not match the required format", side)
	}
	versionText, ok := root["version"].(string)
	if !ok || !reuseVersionPattern.MatchString(versionText) {
		return reuseInput{}, fmt.Errorf("%s: version does not match the required format", side)
	}
	required, err := parseReuseFieldMap(root["required"], "required", side, true)
	if err != nil {
		return reuseInput{}, err
	}
	optional, err := parseReuseFieldMap(root["optional"], "optional", side, false)
	if err != nil {
		return reuseInput{}, err
	}
	for _, key := range sortedReuseFieldKeys(required) {
		if _, ok := optional[key]; ok {
			return reuseInput{}, fmt.Errorf("%s: a field is declared in both required and optional", side)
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
	for _, key := range sortedReuseMapKeys(object) {
		if key == "" {
			return nil, fmt.Errorf("%s: %s field names must be nonempty", side, name)
		}
		fieldType, ok := object[key].(string)
		if !ok || (fieldType != "string" && fieldType != "integer") {
			return nil, fmt.Errorf("%s: %s field declaration must use type string or integer", side, name)
		}
		fields[key] = fieldType
	}
	return fields, nil
}

func validateReuseRows(input reuseInput, side string) error {
	for i, row := range input.rows {
		for _, key := range sortedReuseMapKeys(row) {
			want, ok := input.required[key]
			if !ok {
				want, ok = input.optional[key]
			}
			if !ok {
				return fmt.Errorf("%s: row %d has an undeclared field", side, i+1)
			}
			if !reuseValueMatchesType(row[key], want) {
				return fmt.Errorf("%s: row %d field must have type %s", side, i+1, want)
			}
		}
		for _, key := range sortedReuseFieldKeys(input.required) {
			if _, ok := row[key]; !ok {
				return fmt.Errorf("%s: row %d is missing a required field", side, i+1)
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

func sortedReuseMapKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func decodeReuseStrictJSON(data []byte) (any, error) {
	if len(data) == 0 {
		return nil, errReuseEmptyJSON
	}
	if !utf8.Valid(data) {
		return nil, errReuseInvalidUTF8
	}
	if err := validateReuseSurrogateEscapes(data); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	budget := &reuseJSONBudget{remaining: reuseJSONMaxNodes}
	value, err := decodeReuseJSONValue(decoder, 0, budget)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err == io.EOF {
		return value, nil
	}
	return nil, errReuseTrailingJSON
}

func validateReuseSurrogateEscapes(data []byte) error {
	for i := 0; i < len(data); i++ {
		if data[i] != '"' {
			continue
		}
		i++
		for i < len(data) {
			ch := data[i]
			if ch == '"' {
				break
			}
			if ch != '\\' {
				i++
				continue
			}
			i++
			if i >= len(data) {
				return errReuseMalformedJSON
			}
			esc := data[i]
			if esc == 'u' {
				if i+4 >= len(data) {
					return errReuseMalformedJSON
				}
				code, ok := reuseHex4(data[i+1 : i+5])
				if !ok {
					return errReuseMalformedJSON
				}
				i += 5
				if code >= 0xD800 && code <= 0xDBFF {
					if i >= len(data) || data[i] != '\\' || i+1 >= len(data) || data[i+1] != 'u' {
						return errReuseUnpairedSurrogate
					}
					if i+5 >= len(data) {
						return errReuseMalformedJSON
					}
					low, ok := reuseHex4(data[i+2 : i+6])
					if !ok {
						return errReuseMalformedJSON
					}
					if low < 0xDC00 || low > 0xDFFF {
						return errReuseUnpairedSurrogate
					}
					i += 6
				} else if code >= 0xDC00 && code <= 0xDFFF {
					return errReuseUnpairedSurrogate
				}
				continue
			}
			switch esc {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				i++
			default:
				return errReuseMalformedJSON
			}
		}
	}
	return nil
}

func reuseHex4(data []byte) (int, bool) {
	if len(data) != 4 {
		return 0, false
	}
	value := 0
	for _, ch := range data {
		value <<= 4
		switch {
		case ch >= '0' && ch <= '9':
			value |= int(ch - '0')
		case ch >= 'a' && ch <= 'f':
			value |= int(ch-'a') + 10
		case ch >= 'A' && ch <= 'F':
			value |= int(ch-'A') + 10
		default:
			return 0, false
		}
	}
	return value, true
}

func decodeReuseJSONValue(decoder *json.Decoder, depth int, budget *reuseJSONBudget) (any, error) {
	if err := budget.spend(); err != nil {
		return nil, err
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, errReuseMalformedJSON
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	// depth counts containers enclosing this value: the root container is
	// depth 0, a scalar may appear at depth reuseJSONMaxDepth, and a container
	// at that depth would exceed the limit whether empty or not.
	if depth >= reuseJSONMaxDepth {
		return nil, errReuseJSONDepth
	}
	switch delim {
	case '{':
		object := make(map[string]any)
		for decoder.More() {
			if err := budget.spend(); err != nil {
				return nil, err
			}
			keyToken, err := decoder.Token()
			if err != nil {
				return nil, errReuseMalformedJSON
			}
			key, ok := keyToken.(string)
			if !ok {
				return nil, errReuseMalformedJSON
			}
			if _, exists := object[key]; exists {
				return nil, errReuseDuplicateKey
			}
			value, err := decodeReuseJSONValue(decoder, depth+1, budget)
			if err != nil {
				return nil, err
			}
			object[key] = value
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim('}') {
			return nil, errReuseMalformedJSON
		}
		return object, nil
	case '[':
		array := make([]any, 0)
		for decoder.More() {
			value, err := decodeReuseJSONValue(decoder, depth+1, budget)
			if err != nil {
				return nil, err
			}
			array = append(array, value)
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim(']') {
			return nil, errReuseMalformedJSON
		}
		return array, nil
	default:
		return nil, errReuseMalformedJSON
	}
}
