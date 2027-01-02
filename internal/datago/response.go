package datago

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type ResponseEnvelope struct {
	Redactions     int             `json:"redaction_count,omitempty"`
	OK             bool            `json:"ok"`
	Provider       string          `json:"provider"`
	Dataset        string          `json:"dataset"`
	Operation      string          `json:"operation"`
	StatusCode     int             `json:"status_code"`
	ContentType    string          `json:"content_type,omitempty"`
	SemanticStatus string          `json:"semantic_status"`
	Message        string          `json:"message,omitempty"`
	ProviderStatus *ProviderStatus `json:"provider_status,omitempty"`
	URL            string          `json:"url"`
	Body           string          `json:"body"`
}

type ProviderStatus struct {
	OK           bool   `json:"ok"`
	Source       string `json:"source"`
	Code         string `json:"code,omitempty"`
	Message      string `json:"message,omitempty"`
	ReasonCode   string `json:"reason_code,omitempty"`
	AuthMessage  string `json:"auth_message,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

type ResponseIntegrity struct {
	OK           bool     `json:"ok"`
	RowCount     int      `json:"row_count"`
	CurrentCount *int     `json:"current_count,omitempty"`
	TotalCount   *int     `json:"total_count,omitempty"`
	Page         *int     `json:"page,omitempty"`
	PerPage      *int     `json:"per_page,omitempty"`
	NumOfRows    *int     `json:"num_of_rows,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

// TrimBOM drops one leading UTF-8 byte-order mark and surrounding space.
func TrimBOM(body []byte) []byte {
	return bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte("\ufeff")))
}

func RowsFromJSON(data []byte) ([]map[string]any, error) {
	var payload any
	if err := json.Unmarshal(TrimBOM(data), &payload); err != nil {
		return nil, fmt.Errorf("input is not JSON: %w", err)
	}
	rows := findRows(payload)
	if rows == nil {
		return nil, fmt.Errorf("could not find JSON rows; expected an array, {rows:[...]}, or data.go.kr response.body.items.item")
	}
	return rows, nil
}

func InspectResponseIntegrity(body []byte, rows []map[string]any) ResponseIntegrity {
	report := ResponseIntegrity{
		OK:       true,
		RowCount: len(rows),
	}
	trimmed := TrimBOM(body)
	if len(trimmed) == 0 {
		return report
	}
	var payload any
	if err := json.Unmarshal(trimmed, &payload); err == nil {
		report.CurrentCount = intPointerFromPayload(payload, "currentCount", "current_count")
		report.TotalCount = intPointerFromPayload(payload, "totalCount", "total_count")
		report.Page = intPointerFromPayload(payload, "page", "pageNo", "startPage")
		report.PerPage = intPointerFromPayload(payload, "perPage", "pageSize")
		report.NumOfRows = intPointerFromPayload(payload, "numOfRows")
	} else {
		report.CurrentCount = intPointerFromXML(trimmed, "currentCount")
		report.TotalCount = intPointerFromXML(trimmed, "totalCount")
		report.Page = intPointerFromXML(trimmed, "page", "pageNo", "startPage")
		report.PerPage = intPointerFromXML(trimmed, "perPage", "pageSize")
		report.NumOfRows = intPointerFromXML(trimmed, "numOfRows")
	}
	if report.CurrentCount != nil && *report.CurrentCount != report.RowCount {
		report.Warnings = append(report.Warnings, "row_count_mismatch_current_count")
	}
	if report.TotalCount != nil && report.RowCount > *report.TotalCount {
		report.Warnings = append(report.Warnings, "row_count_exceeds_total_count")
	}
	if report.TotalCount != nil && report.CurrentCount != nil && *report.CurrentCount > *report.TotalCount {
		report.Warnings = append(report.Warnings, "current_count_exceeds_total_count")
	}
	if report.NumOfRows != nil && report.RowCount > *report.NumOfRows {
		report.Warnings = append(report.Warnings, "row_count_exceeds_num_of_rows")
	}
	if report.PerPage != nil && report.RowCount > *report.PerPage {
		report.Warnings = append(report.Warnings, "row_count_exceeds_per_page")
	}
	report.OK = len(report.Warnings) == 0
	return report
}

func ClassifyResponse(statusCode int, contentType string, body []byte) (bool, string, string, *ProviderStatus) {
	if statusCode < 200 || statusCode >= 300 {
		return false, "http_error", fmt.Sprintf("HTTP %d", statusCode), nil
	}
	trimmed := TrimBOM(body)
	if len(trimmed) == 0 {
		return true, "empty_response", "", nil
	}
	lowerContentType := strings.ToLower(contentType)
	lowerBody := strings.ToLower(string(trimmed[:min(len(trimmed), 256)]))
	if strings.Contains(lowerContentType, "html") || strings.HasPrefix(lowerBody, "<!doctype html") || strings.HasPrefix(lowerBody, "<html") {
		return false, "html_response", "provider returned HTML instead of data", nil
	}
	if strings.Contains(lowerContentType, "json") || strings.HasPrefix(string(trimmed), "{") || strings.HasPrefix(string(trimmed), "[") {
		var payload any
		if err := json.Unmarshal(trimmed, &payload); err == nil {
			if status, ok := providerResult(payload); ok {
				if providerCodeOK(status.Code) {
					status.OK = true
					return true, "provider_ok", status.Message, &status
				}
				status.OK = false
				msg := status.Message
				if msg == "" {
					msg = "provider returned resultCode " + status.Code
				}
				return false, "provider_error", msg, &status
			}
			return true, "json_response", "", nil
		}
	}
	if status, ok := xmlProviderStatus(trimmed); ok {
		if providerCodeOK(status.Code) || providerCodeOK(status.ReasonCode) {
			status.OK = true
			return true, "provider_ok", status.Message, &status
		}
		status.OK = false
		msg := status.Message
		if msg == "" {
			msg = status.AuthMessage
		}
		if msg == "" && status.Code != "" {
			msg = "provider returned resultCode " + status.Code
		}
		if msg == "" && status.ReasonCode != "" {
			msg = "provider returned returnReasonCode " + status.ReasonCode
		}
		return false, "provider_error", msg, &status
	}
	if strings.HasPrefix(string(trimmed), "<") {
		return true, "xml_response", "", nil
	}
	return true, "unclassified_response", "", nil
}

// ClassifyEndpointResponse preserves generic code handling except for the
// Daejeon restaurant API's observed C00 normal-service envelope. This is a
// provider contract for one endpoint, not a global success-code alias.
func ClassifyEndpointResponse(endpoint string, statusCode int, contentType string, body []byte) (bool, string, string, *ProviderStatus) {
	ok, semantic, message, status := ClassifyResponse(statusCode, contentType, body)
	if ok || statusCode < 200 || statusCode >= 300 || semantic != "provider_error" {
		return ok, semantic, message, status
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() != "apis.data.go.kr" || u.Port() != "" || u.User != nil || u.EscapedPath() != "/6300000/openapi2022/restrnt/getrestrnt" {
		return ok, semantic, message, status
	}
	var payload struct {
		Response struct {
			Header struct {
				Code    string `json:"resultCode"`
				Message string `json:"resultMsg"`
			} `json:"header"`
			Body json.RawMessage `json:"body"`
		} `json:"response"`
	}
	if json.Unmarshal(TrimBOM(body), &payload) != nil || payload.Response.Header.Code != "C00" || len(payload.Response.Body) == 0 || bytes.Equal(bytes.TrimSpace(payload.Response.Body), []byte("null")) {
		return ok, semantic, message, status
	}
	var responseBody map[string]json.RawMessage
	if json.Unmarshal(payload.Response.Body, &responseBody) != nil || responseBody == nil {
		return ok, semantic, message, status
	}
	normalMessage := strings.ToUpper(strings.TrimSpace(payload.Response.Header.Message))
	switch normalMessage {
	case "NORMAL SERVICE", "NORMAL_SERVICE", "SUCCESS", "정상", "정상 처리", "정상처리", "성공":
	default:
		return ok, semantic, message, status
	}
	status = &ProviderStatus{Source: "resultCode/resultMsg", Code: "C00", Message: payload.Response.Header.Message, OK: true}
	return true, "provider_ok", status.Message, status
}

func providerResult(value any) (ProviderStatus, bool) {
	switch typed := value.(type) {
	case map[string]any:
		code := stringValue(typed["resultCode"])
		msg := stringValue(typed["resultMsg"])
		if code != "" {
			return ProviderStatus{
				Source:  "resultCode/resultMsg",
				Code:    code,
				Message: msg,
			}, true
		}
		if header, ok := typed["header"]; ok {
			if status, ok := providerResult(header); ok {
				return status, ok
			}
		}
		if response, ok := typed["response"]; ok {
			if status, ok := providerResult(response); ok {
				return status, ok
			}
		}
		for _, child := range typed {
			if status, ok := providerResult(child); ok {
				return status, ok
			}
		}
	case []any:
		for _, child := range typed {
			if status, ok := providerResult(child); ok {
				return status, ok
			}
		}
	}
	return ProviderStatus{}, false
}

func providerCodeOK(code string) bool {
	code = strings.TrimSpace(strings.ToUpper(code))
	return code == "00" || code == "0" || code == "INFO-00" || code == "NORMAL_SERVICE"
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case float64:
		return fmt.Sprintf("%.0f", typed)
	default:
		return ""
	}
}

func xmlTagValue(body []byte, tag string) string {
	pattern := regexp.MustCompile(`(?is)<` + regexp.QuoteMeta(tag) + `>\s*([^<]+?)\s*</` + regexp.QuoteMeta(tag) + `>`)
	match := pattern.FindSubmatch(body)
	if len(match) != 2 {
		return ""
	}
	return strings.TrimSpace(string(match[1]))
}

func xmlProviderStatus(body []byte) (ProviderStatus, bool) {
	if code := xmlTagValue(body, "resultCode"); code != "" {
		return ProviderStatus{
			Source:  "resultCode/resultMsg",
			Code:    code,
			Message: xmlTagValue(body, "resultMsg"),
		}, true
	}
	reasonCode := xmlTagValue(body, "returnReasonCode")
	authMessage := xmlTagValue(body, "returnAuthMsg")
	errorMessage := xmlTagValue(body, "errMsg")
	if reasonCode == "" && authMessage == "" && errorMessage == "" {
		return ProviderStatus{}, false
	}
	return ProviderStatus{
		Source:       "OpenAPI_ServiceResponse/cmmMsgHeader",
		ReasonCode:   reasonCode,
		AuthMessage:  authMessage,
		ErrorMessage: errorMessage,
		Message:      firstProviderMessage(authMessage, errorMessage),
	}, true
}

func firstProviderMessage(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func findRows(value any) []map[string]any {
	switch typed := value.(type) {
	case []any:
		return objectRows(typed)
	case map[string]any:
		for _, path := range [][]string{
			{"rows"},
			{"results"},
			{"data"},
			{"body"},
			{"response", "body", "items", "item"},
			{"response", "body", "items"},
		} {
			if rows := rowsAtPath(typed, path); rows != nil {
				return rows
			}
		}
		if rows := serviceRows(typed); rows != nil {
			return rows
		}
		if body, ok := typed["body"].(string); ok {
			var nested any
			if err := json.Unmarshal(TrimBOM([]byte(body)), &nested); err == nil {
				return findRows(nested)
			}
		}
	}
	return nil
}

func rowsAtPath(root map[string]any, path []string) []map[string]any {
	var current any = root
	for _, key := range path {
		obj, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = obj[key]
	}
	switch typed := current.(type) {
	case []any:
		return objectRows(typed)
	case map[string]any:
		return []map[string]any{typed}
	case string:
		// data.go.kr JSON sends an empty page as "items": "", the same as [].
		if path[len(path)-1] == "items" && strings.TrimSpace(typed) == "" {
			return []map[string]any{}
		}
		return nil
	default:
		return nil
	}
}

// serviceRows reads the Seoul Open Data shape {"<Service>":{"RESULT":{...},
// "list_total_count":N,"row":[...]}}: one top-level key whose object holds
// row next to RESULT or list_total_count.
func serviceRows(root map[string]any) []map[string]any {
	if len(root) != 1 {
		return nil
	}
	for _, v := range root {
		service, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		_, hasResult := service["RESULT"]
		_, hasTotal := service["list_total_count"]
		if !hasResult && !hasTotal {
			return nil
		}
		// A RESULT code other than INFO-000 is a provider error, not rows.
		if result, ok := service["RESULT"].(map[string]any); ok {
			if code, ok := result["CODE"].(string); ok && !strings.EqualFold(strings.TrimSpace(code), "INFO-000") {
				return nil
			}
		}
		switch row := service["row"].(type) {
		case []any:
			return objectRows(row)
		case map[string]any:
			return []map[string]any{row}
		}
	}
	return nil
}

func objectRows(values []any) []map[string]any {
	rows := make([]map[string]any, 0, len(values))
	for _, value := range values {
		obj, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		rows = append(rows, obj)
	}
	return rows
}

func intPointerFromPayload(value any, names ...string) *int {
	if number, ok := findIntByNames(value, names); ok {
		return &number
	}
	return nil
}

func findIntByNames(value any, names []string) (int, bool) {
	switch typed := value.(type) {
	case map[string]any:
		for _, name := range names {
			if number, ok := intFromAny(typed[name]); ok {
				return number, true
			}
		}
		for _, child := range typed {
			if number, ok := findIntByNames(child, names); ok {
				return number, true
			}
		}
	case []any:
		for _, child := range typed {
			if number, ok := findIntByNames(child, names); ok {
				return number, true
			}
		}
	case string:
		var nested any
		trimmed := strings.TrimSpace(typed)
		if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Unmarshal([]byte(trimmed), &nested) == nil {
			return findIntByNames(nested, names)
		}
	}
	return 0, false
}

func intPointerFromXML(body []byte, tags ...string) *int {
	for _, tag := range tags {
		if number, ok := intFromAny(xmlTagValue(body, tag)); ok {
			return &number
		}
	}
	return nil
}

func intFromAny(value any) (int, bool) {
	switch typed := value.(type) {
	case nil:
		return 0, false
	case float64:
		return int(typed), true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, false
		}
		number, err := strconv.Atoi(trimmed)
		if err != nil {
			return 0, false
		}
		return number, true
	default:
		return 0, false
	}
}
