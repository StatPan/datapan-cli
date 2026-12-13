package cli

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Unlike general verification, the child ABI requires positive status at the
// provider envelope's header, never a code found in an arbitrary result row.
func healthStaticProviderVerified(response healthHTTPResponse, shard int) bool {
	body := bytes.TrimSpace(bytes.TrimPrefix(response.Body, []byte("\xef\xbb\xbf")))
	if response.StatusCode != http.StatusOK || len(body) == 0 ||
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
		// Only the reviewed envelope and header fields can provide status.
		// Reject alternate indicators (including mixed success and error)
		// outside item rows; never inspect row fields as provider status.
		if json.Unmarshal(body, &document) != nil || len(document) != 1 || json.Unmarshal(document["response"], &envelope) != nil ||
			len(envelope) != 2 || json.Unmarshal(envelope["header"], &header) != nil || len(header) != 2 ||
			!healthStaticJSONBody(envelope["body"]) ||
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
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "00", "0", "INFO-00", "NORMAL_SERVICE":
		return true
	case "C00":
		// The Daejeon restaurant operation is the only reviewed C00 alias.
		return shard == 4 && body[0] == '{'
	default:
		return false
	}
}

// Only known gateway body containers and paging fields are accepted. A
// provider error wrapper in the body or items container cannot be mistaken
// for a successful response. A row itself is opaque to status verification.
func healthStaticJSONBody(raw json.RawMessage) bool {
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil || body == nil {
		return false
	}
	for name, value := range body {
		switch name {
		case "items":
			if !healthStaticJSONItems(value) {
				return false
			}
		case "pageNo", "numOfRows", "totalCount":
			count := string(value)
			if len(count) >= 2 && count[0] == '"' && count[len(count)-1] == '"' {
				count = count[1 : len(count)-1]
			}
			if !healthStaticPageCount(count) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func healthStaticJSONItems(raw json.RawMessage) bool {
	value := bytes.TrimSpace(raw)
	if bytes.Equal(value, []byte(`""`)) {
		return true // The gateway also represents an empty item list as a blank string.
	}
	if bytes.HasPrefix(value, []byte{'{'}) {
		var wrapper map[string]json.RawMessage
		if json.Unmarshal(value, &wrapper) != nil || len(wrapper) > 1 {
			return false
		}
		if len(wrapper) == 0 {
			return true
		}
		value = bytes.TrimSpace(wrapper["item"])
		if bytes.HasPrefix(value, []byte{'{'}) {
			return true // Single row in the XML-shaped JSON encoding.
		}
	}
	if !bytes.HasPrefix(value, []byte{'['}) {
		return false
	}
	var rows []json.RawMessage
	if json.Unmarshal(value, &rows) != nil {
		return false
	}
	for _, row := range rows {
		if !bytes.HasPrefix(bytes.TrimSpace(row), []byte{'{'}) {
			return false
		}
	}
	return true
}

func healthStaticPageCount(value string) bool {
	if value == "" {
		return false
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func healthStaticXMLHeader(body []byte) (code, message string, ok bool) {
	doc, err := decodeHealthBoundedResponseXML(body)
	if err != nil {
		return "", "", false
	}
	root := xml.Name{Local: "response"}
	header := xml.Name{Local: "header"}
	headers := healthXMLSelect(doc, []xml.Name{root, header}, nil)
	bodies := healthXMLSelect(doc, []xml.Name{root, {Local: "body"}}, nil)
	if len(headers) != 1 || len(bodies) != 1 || !healthStaticXMLBody(doc, bodies[0]) ||
		doc.Nodes[doc.Root].HasAttributes || len(doc.Nodes[doc.Root].Children) != 2 || len(bytes.TrimSpace(doc.Nodes[doc.Root].Text)) != 0 {
		return "", "", false
	}
	headerNode := doc.Nodes[headers[0]]
	if headerNode.HasAttributes || len(headerNode.Children) != 2 || len(bytes.TrimSpace(headerNode.Text)) != 0 {
		return "", "", false
	}
	text := func(field string) (string, bool) {
		matches := healthXMLSelect(doc, []xml.Name{root, header, {Local: field}}, nil)
		if len(matches) != 1 {
			return "", false
		}
		node := doc.Nodes[matches[0]]
		if node.HasAttributes || len(node.Children) != 0 || len(node.Text) > 256 {
			return "", false
		}
		return string(node.Text), true
	}
	code, hasCode := text("resultCode")
	message, hasMessage := text("resultMsg")
	return code, message, hasCode && hasMessage
}

func healthStaticXMLBody(doc *healthResponseXMLDocument, index int) bool {
	body := doc.Nodes[index]
	if body.HasAttributes || len(bytes.TrimSpace(body.Text)) != 0 {
		return false
	}
	seen := make(map[xml.Name]bool, 4)
	for _, child := range body.Children {
		node := doc.Nodes[child]
		if node.HasAttributes || node.Name.Space != "" || seen[node.Name] {
			return false
		}
		seen[node.Name] = true
		switch node.Name.Local {
		case "items":
			if len(bytes.TrimSpace(node.Text)) != 0 {
				return false
			}
			for _, item := range node.Children {
				if doc.Nodes[item].Name != (xml.Name{Local: "item"}) {
					return false
				}
			}
		case "pageNo", "numOfRows", "totalCount":
			if len(node.Children) != 0 || !healthStaticPageCount(string(bytes.TrimSpace(node.Text))) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
