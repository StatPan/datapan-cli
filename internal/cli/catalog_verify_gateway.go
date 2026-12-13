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
	switch body[0] {
	case '{':
		return verificationJSONGateway(json.NewDecoder(bytes.NewReader(body)), gatewayDocument)
	case '<':
		d := xml.NewDecoder(bytes.NewReader(body))
		for {
			token, err := d.Token()
			if err != nil {
				break
			}
			if root, ok := token.(xml.StartElement); ok {
				if node := gatewayDocument.child(root.Name.Local); node != gatewayUnrecognized {
					return verificationXMLGateway(d, node)
				}
				break
			}
		}
	}
	return verificationGatewayNone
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

func (n verificationGatewayNode) signal(field, value string) verificationGatewaySignal {
	value = strings.TrimSpace(value)
	if value == verificationQuotaCode || ((field == "returnReasonCode" || field == "resultCode") && value == "22") {
		return verificationGatewayQuota
	}
	if value == "" {
		return verificationGatewayNone
	}
	// Leave ordinary resultCode classification (including endpoint-specific
	// success aliases) to the executor. Explicit gateway errors override it.
	if field == "returnReasonCode" || (n == gatewayErrorHeader && field == "resultCode") {
		if value != "0" && value != "00" {
			return verificationGatewayFailure
		}
	} else if field == "errMsg" || field == "returnAuthMsg" {
		return verificationGatewayFailure
	}
	return verificationGatewayNone
}

// Read in wire order so duplicate fields cannot overwrite a gateway error.
func verificationJSONGateway(d *json.Decoder, node verificationGatewayNode) verificationGatewaySignal {
	start, err := d.Token()
	if err != nil {
		return verificationGatewayNone
	}
	var signal verificationGatewaySignal
	if start == json.Delim('[') && (node == gatewayItems || node == gatewayItem) {
		for d.More() {
			var value json.RawMessage
			if d.Decode(&value) != nil {
				break
			}
			if len(value) > 0 && value[0] == '{' {
				signal = max(signal, verificationJSONGateway(json.NewDecoder(bytes.NewReader(value)), gatewayItem))
			}
			if signal == verificationGatewayQuota {
				break
			}
		}
		return signal
	}
	if start != json.Delim('{') {
		return verificationGatewayNone
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			break
		}
		field, _ := key.(string)
		var value json.RawMessage
		if d.Decode(&value) != nil {
			break
		}
		if child := node.child(field); child != gatewayUnrecognized {
			signal = max(signal, verificationJSONGateway(json.NewDecoder(bytes.NewReader(value)), child))
		} else if node.statusField(field) && len(value) > 0 {
			var text string
			if value[0] == '"' {
				_ = json.Unmarshal(value, &text)
			} else if (field == "resultCode" || field == "returnReasonCode") && value[0] >= '0' && value[0] <= '9' {
				text = string(value)
			}
			signal = max(signal, node.signal(field, text))
		}
		if signal == verificationGatewayQuota {
			break
		}
	}
	return signal
}

func verificationXMLGateway(d *xml.Decoder, node verificationGatewayNode) verificationGatewaySignal {
	var signal verificationGatewaySignal
	for {
		token, err := d.Token()
		if err != nil {
			return signal
		}
		switch t := token.(type) {
		case xml.EndElement:
			return signal
		case xml.StartElement:
			field := t.Name.Local
			if node.statusField(field) {
				var value string
				if d.DecodeElement(&value, &t) != nil {
					return signal
				}
				signal = max(signal, node.signal(field, value))
			} else if child := node.child(field); child != gatewayUnrecognized {
				signal = max(signal, verificationXMLGateway(d, child))
			} else if d.Skip() != nil {
				return signal
			}
			if signal == verificationGatewayQuota {
				return signal
			}
		}
	}
}

// ODcloud is a data.go.kr gateway in the Registry dependency classifier.
func verificationGatewayHost(host string) bool {
	return host == "data.go.kr" || host == "api.odcloud.kr" || strings.HasSuffix(host, ".data.go.kr")
}
