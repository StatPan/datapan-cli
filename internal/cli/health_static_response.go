package cli

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"strings"
	"unicode/utf8"
)

// Unlike general verification, the child ABI requires positive status at the
// provider envelope's header, never a code found in an arbitrary result row.
func healthStaticProviderVerified(response healthHTTPResponse, shard int) bool {
	body := bytes.TrimSpace(bytes.TrimPrefix(response.Body, []byte("\xef\xbb\xbf")))
	if response.StatusCode < 200 || response.StatusCode >= 300 || len(body) == 0 ||
		strings.Contains(response.ContentType, "html") || !utf8.Valid(body) {
		return false
	}
	var code, message string
	switch body[0] {
	case '{':
		if preflightHealthResponseJSON(body) != nil {
			return false
		}
		var document map[string]json.RawMessage
		var envelope map[string]json.RawMessage
		var header map[string]json.RawMessage
		if json.Unmarshal(body, &document) != nil || len(document) != 1 || json.Unmarshal(document["response"], &envelope) != nil ||
			json.Unmarshal(envelope["header"], &header) != nil ||
			!bytes.HasPrefix(bytes.TrimSpace(envelope["body"]), []byte{'{'}) ||
			json.Unmarshal(header["resultMsg"], &message) != nil {
			return false
		}
		if json.Unmarshal(header["resultCode"], &code) != nil {
			// Accept exactly the integer zero, not a rounded or fractional code.
			if string(header["resultCode"]) != "0" {
				return false
			}
			code = "0"
		}
	case '<':
		var ok bool
		code, message, ok = healthStaticXMLHeader(body)
		if !ok {
			return false
		}
	default:
		return false
	}
	switch strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(message), ".")) {
	case "NORMAL SERVICE", "NORMAL_SERVICE", "SUCCESS", "정상", "정상 처리", "정상처리", "성공":
	default:
		return false
	}
	switch strings.TrimSpace(code) {
	case "00", "0", "INFO-00", "NORMAL_SERVICE":
		return true
	case "C00":
		// The Daejeon restaurant operation is the only reviewed C00 alias.
		return shard == 4 && body[0] == '{'
	default:
		return false
	}
}

func healthStaticXMLHeader(body []byte) (code, message string, ok bool) {
	doc, err := decodeHealthBoundedResponseXML(body)
	if err != nil {
		return "", "", false
	}
	root := xml.Name{Local: "response"}
	header := xml.Name{Local: "header"}
	if len(healthXMLSelect(doc, []xml.Name{root, header}, nil)) != 1 ||
		len(healthXMLSelect(doc, []xml.Name{root, {Local: "body"}}, nil)) != 1 ||
		len(doc.Nodes[doc.Root].Children) != 2 || len(bytes.TrimSpace(doc.Nodes[doc.Root].Text)) != 0 {
		return "", "", false
	}
	text := func(field string) (string, bool) {
		matches := healthXMLSelect(doc, []xml.Name{root, header, {Local: field}}, nil)
		if len(matches) != 1 {
			return "", false
		}
		node := doc.Nodes[matches[0]]
		if len(node.Children) != 0 || len(node.Text) > 256 {
			return "", false
		}
		return string(node.Text), true
	}
	code, hasCode := text("resultCode")
	message, hasMessage := text("resultMsg")
	return code, message, hasCode && hasMessage
}
