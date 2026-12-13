package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var catalogProofEndpoint = regexp.MustCompile(`^https://apis\.data\.go\.kr(?:/[A-Za-z0-9_.-]+)+$`)

// Reproduce the reviewed Registry scope from canonical bytes, including rights,
// defaults and parameter shape. The scope excludes only the derived flags.
func catalogRequirednessScope(raw []byte, operationIndex int, proof catalogRequirednessProof) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var dataset map[string]any
	if dec.Decode(&dataset) != nil || !validSHA256Digest(proof.Scope) {
		return ""
	}
	operations, _ := dataset["operations"].([]any)
	if operationIndex >= len(operations) {
		return ""
	}
	op, _ := operations[operationIndex].(map[string]any)
	opSource, _ := op["source"].(map[string]any)
	opRaw, _ := opSource["raw"].(map[string]any)
	datasetSource, _ := dataset["source"].(map[string]any)
	datasetRaw, _ := datasetSource["raw"].(map[string]any)
	endpoint, _ := op["endpoint"].(string)
	name, _ := op["name"].(string)
	if dataset["id"] != proof.Dataset || opRaw["operation_seq"] != proof.Sequence || opSource["system"] != catalogDataGoProvider || opRaw["api_type"] != "REST" || opRaw["list_id"] != proof.Dataset || opRaw["operation_url"] != endpoint || opRaw["operation_nm"] != name || name == "" || !catalogProofEndpoint.MatchString(endpoint) {
		return ""
	}
	for part := range strings.SplitSeq(endpoint, "/") {
		if part == "." || part == ".." {
			return ""
		}
	}
	for _, owner := range []map[string]any{op, opRaw} {
		for _, field := range []string{"method", "http_method"} {
			if value, exists := owner[field]; exists && value != "GET" {
				return ""
			}
		}
	}
	var identity strings.Builder
	for _, field := range []string{catalogDataGoProvider, proof.Dataset, "REST", catalogDataGoProvider, proof.Sequence, endpoint, "GET", name} {
		identity.WriteString(strconv.Itoa(len(field)))
		identity.WriteByte(':')
		identity.WriteString(field)
	}
	if catalogScopeSHA([]byte(identity.String())) != proof.OperationID {
		return ""
	}
	access := map[string]string{"is_charged": "무료", "is_confirmed_for_dev_nm": "자동승인", "is_confirmed_for_prod_nm": "자동승인", "is_deleted": "N", "is_list_deleted": "N", "share_scope_nm": "행정/공공/민간"}
	for field, expect := range access {
		if opRaw[field] != expect {
			return ""
		}
	}
	rights := make([]map[string]any, 0, 4)
	for _, owner := range []map[string]any{dataset, datasetRaw, op, opRaw} {
		row := make(map[string]any)
		for _, field := range []string{"license", "license_type", "lic", "rights", "third_party_rights", "ownership_grounds", "is_charged", "share_scope_nm"} {
			if value, exists := owner[field]; exists {
				row[field] = value
			}
		}
		for field := range access {
			if value, exists := owner[field]; exists {
				row[field] = value
			}
		}
		rights = append(rights, row)
	}
	params, _ := op["request_params"].([]any)
	request := make([]json.RawMessage, 0, len(params))
	for _, value := range params {
		param, ok := value.(map[string]any)
		if !ok {
			return ""
		}
		param = maps.Clone(param)
		delete(param, "required")
		data := catalogScopeJSON(param)
		if data == nil {
			return ""
		}
		request = append(request, data)
	}
	slices.SortFunc(request, func(a, b json.RawMessage) int { return bytes.Compare(a, b) })
	data := catalogScopeJSON(map[string]any{"operation_id": proof.OperationID, "request": request, "rights": rights, "raw_api_id": opRaw["id"], "source_url": opSource["url"], "defaults": op["default_params"]})
	if data == nil {
		return ""
	}
	return catalogScopeSHA(data)
}

func catalogScopeJSON(value any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(value) != nil {
		return nil
	}
	// Match Registry's compact UTF-8 JSON. Go also escapes U+2028/U+2029;
	// a string-aware replacement preserves a literal backslash-u sequence.
	data := bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})
	if !bytes.Contains(data, []byte(`\u202`)) {
		return data
	}
	var normalized bytes.Buffer
	for i := 0; i < len(data); i++ {
		if data[i] == '\\' && i+1 < len(data) {
			if bytes.HasPrefix(data[i:], []byte(`\u2028`)) || bytes.HasPrefix(data[i:], []byte(`\u2029`)) {
				normalized.WriteRune(' ' + rune(data[i+5]-'8'))
				i += 5
				continue
			}
			normalized.WriteByte(data[i])
			i++
		}
		normalized.WriteByte(data[i])
	}
	return normalized.Bytes()
}

func catalogScopeSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
