package cli

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strings"
)

const verificationQuotaCode = "LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"

type verificationGatewaySignal int

// Stronger signals win independently of field order. In particular, a quota
// stop takes precedence over any other gateway failure in the same response.
const (
	verificationGatewayNone verificationGatewaySignal = iota
	verificationGatewayFailure
	verificationGatewayQuota
)

// Inspect the same bounded body the regular executor can consume, before its
// normal classifier can mistake a mixed success/error envelope for success.
func inspectVerificationGateway(resp *http.Response) (verificationGatewaySignal, error) {
	if resp.Body == nil {
		return verificationGatewayNone, errors.New("provider response body is missing")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCallResponseBytes+1))
	_ = resp.Body.Close()
	resp.Body = nil
	if signal := verificationGatewayEnvelope(data); signal != verificationGatewayNone {
		return signal, nil
	}
	if err != nil {
		return verificationGatewayNone, errors.New("provider response read failed")
	}
	if int64(len(data)) > maxCallResponseBytes {
		return verificationGatewayNone, errors.New("provider response exceeds local response ceiling")
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	return verificationGatewayNone, nil
}

func verificationGatewayEnvelope(body []byte) verificationGatewaySignal {
	body = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte("\xef\xbb\xbf")))
	if len(body) == 0 {
		return verificationGatewayNone
	}
	var evidence verificationGatewayEvidence
	switch body[0] {
	case '{':
		evidence.readJSON(json.NewDecoder(bytes.NewReader(body)), gatewayDocument)
	case '<':
		d := xml.NewDecoder(bytes.NewReader(body))
		for {
			token, err := d.Token()
			if err != nil {
				break
			}
			if root, ok := token.(xml.StartElement); ok {
				if node := gatewayDocument.child(root.Name.Local); node != gatewayUnrecognized {
					evidence.readXML(d, root, node)
				}
				break
			}
		}
	}
	return evidence.signal
}

type verificationGatewayNode int

const (
	gatewayUnrecognized verificationGatewayNode = iota
	gatewayDocument
	gatewayResponse
	gatewayHeader
	gatewayBody
	gatewayItems
	gatewayItem
	gatewayService
	gatewayErrorHeader
)

// Only named envelope paths are inspected. In body/items only the explicit
// OpenAPI_ServiceResponse wrapper carries status; bare row fields do not.
func (n verificationGatewayNode) child(field string) verificationGatewayNode {
	switch n {
	case gatewayDocument, gatewayResponse:
		switch field {
		case "response":
			if n == gatewayDocument {
				return gatewayResponse
			}
		case "header":
			return gatewayHeader
		case "cmmMsgHeader":
			return gatewayErrorHeader
		case "body":
			return gatewayBody
		case "OpenAPI_ServiceResponse":
			return gatewayService
		}
	case gatewayBody:
		if field == "items" {
			return gatewayItems
		}
		if field == "OpenAPI_ServiceResponse" {
			return gatewayService
		}
	case gatewayItems, gatewayItem:
		if field == "item" && n == gatewayItems {
			return gatewayItem
		}
		if field == "OpenAPI_ServiceResponse" {
			return gatewayService
		}
	case gatewayService:
		if field == "cmmMsgHeader" {
			return gatewayErrorHeader
		}
	}
	return gatewayUnrecognized
}

func (n verificationGatewayNode) statusField(field string) bool {
	if n != gatewayDocument && n != gatewayResponse && n != gatewayHeader && n != gatewayErrorHeader {
		return false
	}
	switch field {
	case "resultCode", "returnReasonCode", "returnAuthMsg", "errMsg", "resultMsg":
		return true
	}
	return false
}

type verificationGatewayEvidence struct {
	signal     verificationGatewaySignal
	resultCode string
}

func (e *verificationGatewayEvidence) observe(n verificationGatewayNode, field, value string) {
	value = strings.TrimSpace(value)
	if value == verificationQuotaCode || ((field == "returnReasonCode" || field == "resultCode") && value == "22") {
		e.signal = verificationGatewayQuota
		return
	}
	if value == "" || e.signal == verificationGatewayQuota {
		return
	}
	switch {
	case field == "returnReasonCode", n == gatewayErrorHeader && field == "resultCode":
		if value != "0" && value != "00" {
			e.signal = verificationGatewayFailure
		}
	case field == "errMsg", field == "returnAuthMsg":
		e.signal = verificationGatewayFailure
	case field == "resultCode":
		// Delegate standalone ordinary codes to the executor, including
		// endpoint-specific aliases. Never let one code overwrite a distinct
		// code in a duplicate field or another recognized header.
		code := strings.ToUpper(value)
		switch code {
		case "00", "0", "INFO-00", "NORMAL_SERVICE":
			code = "00"
		}
		if e.resultCode != "" && e.resultCode != code {
			e.signal = verificationGatewayFailure
		}
		e.resultCode = code
	}
}

// Read in wire order so duplicate fields cannot overwrite a gateway error.
func (e *verificationGatewayEvidence) readJSON(d *json.Decoder, node verificationGatewayNode) {
	start, err := d.Token()
	if err != nil {
		return
	}
	if start == json.Delim('[') && (node == gatewayItems || node == gatewayItem) {
		for d.More() && e.signal != verificationGatewayQuota {
			var value json.RawMessage
			if d.Decode(&value) != nil {
				return
			}
			if len(value) > 0 && value[0] == '{' {
				e.readJSON(json.NewDecoder(bytes.NewReader(value)), gatewayItem)
			}
		}
		return
	}
	if start != json.Delim('{') {
		return
	}
	for d.More() && e.signal != verificationGatewayQuota {
		key, err := d.Token()
		if err != nil {
			return
		}
		field, _ := key.(string)
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return
		}
		if child := node.child(field); child != gatewayUnrecognized {
			e.readJSON(json.NewDecoder(bytes.NewReader(value)), child)
		} else if node.statusField(field) && len(value) > 0 {
			var text string
			if value[0] == '"' {
				_ = json.Unmarshal(value, &text)
			} else if (field == "resultCode" || field == "returnReasonCode") && value[0] >= '0' && value[0] <= '9' {
				text = string(value)
			}
			e.observe(node, field, text)
		}
	}
}

func (e *verificationGatewayEvidence) readXML(d *xml.Decoder, start xml.StartElement, node verificationGatewayNode) {
	for _, attr := range start.Attr {
		if attr.Name.Space != "xmlns" && node.statusField(attr.Name.Local) {
			e.observe(node, attr.Name.Local, attr.Value)
		}
	}
	for e.signal != verificationGatewayQuota {
		token, err := d.Token()
		if err != nil {
			return
		}
		switch t := token.(type) {
		case xml.EndElement:
			return
		case xml.StartElement:
			field := t.Name.Local
			if node.statusField(field) {
				var value string
				if d.DecodeElement(&value, &t) != nil {
					return
				}
				e.observe(node, field, value)
			} else if child := node.child(field); child != gatewayUnrecognized {
				e.readXML(d, t, child)
			} else if d.Skip() != nil {
				return
			}
		}
	}
}

// ODcloud is a data.go.kr gateway in the Registry dependency classifier.
func verificationGatewayHost(host string) bool {
	return host == "data.go.kr" || host == "api.odcloud.kr" || strings.HasSuffix(host, ".data.go.kr")
}
