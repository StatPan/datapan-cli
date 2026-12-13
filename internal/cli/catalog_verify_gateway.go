package cli

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/StatPan/datapan-cli/internal/datago"
)

type verificationGatewaySignal int

// Stronger signals win independently of field order. In particular, a quota
// stop takes precedence over any other gateway failure in the same response.
const (
	verificationGatewayNone verificationGatewaySignal = iota
	verificationGatewayFailure
	verificationGatewayAmbiguous
	verificationGatewayQuota
)

// Inspect the same bounded body the regular executor can consume, before its
// normal classifier can mistake a mixed success/error envelope for success.
func inspectVerificationGateway(resp *http.Response, endpoint string) (verificationGatewaySignal, error) {
	if resp.Body == nil {
		return verificationGatewayNone, errors.New("provider response body is missing")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCallResponseBytes+1))
	_ = resp.Body.Close()
	resp.Body = nil
	evidence := readVerificationGatewayEnvelope(data)
	signal := evidence.signal()
	if signal == verificationGatewayQuota || signal != verificationGatewayNone && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return signal, nil
	}
	if err != nil {
		return verificationGatewayNone, errors.New("provider response read failed")
	}
	if int64(len(data)) > maxCallResponseBytes {
		return verificationGatewayNone, errors.New("provider response exceeds local response ceiling")
	}
	if evidence.count == 1 && !gatewayOrdinarySuccess(evidence.code) && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// Bind legacy success to the single scoped code. The legacy parser
		// can ignore XML attributes or select fields outside the envelope.
		ok, _, _, status := datago.ClassifyEndpointResponse(endpoint, resp.StatusCode, resp.Header.Get("Content-Type"), data)
		if ok && !evidence.matchesLegacy(status) {
			return verificationGatewayFailure, nil
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	return verificationGatewayNone, nil
}

func readVerificationGatewayEnvelope(body []byte) verificationGatewayEvidence {
	body = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte("\xef\xbb\xbf")))
	var evidence verificationGatewayEvidence
	if len(body) == 0 {
		return evidence
	}
	switch body[0] {
	case '{':
		d := json.NewDecoder(bytes.NewReader(body))
		evidence.readJSON(d, gatewayDocument)
		if !evidence.quota {
			if _, err := d.Token(); err != io.EOF {
				evidence.invalid = true
			}
		}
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
					for !evidence.quota && !evidence.invalid {
						tail, err := d.Token()
						if err == io.EOF {
							break
						}
						switch t := tail.(type) {
						case xml.Comment, xml.ProcInst:
						case xml.CharData:
							evidence.invalid = len(bytes.TrimSpace(t)) != 0
						default:
							evidence.invalid = true
						}
					}
				}
				break
			}
		}
	}
	return evidence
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
	quota           bool
	invalid         bool
	explicitFailure bool
	count           int
	code            string
}

func (e verificationGatewayEvidence) signal() verificationGatewaySignal {
	switch {
	case e.quota:
		return verificationGatewayQuota
	case e.invalid, e.count > 1:
		return verificationGatewayAmbiguous
	case e.explicitFailure:
		return verificationGatewayFailure
	default:
		return verificationGatewayNone
	}
}

func (e verificationGatewayEvidence) matchesLegacy(status *datago.ProviderStatus) bool {
	if status == nil {
		return false
	}
	return strings.EqualFold(e.code, gatewayIntegerCode(strings.TrimSpace(status.Code))) ||
		strings.EqualFold(e.code, gatewayIntegerCode(strings.TrimSpace(status.ReasonCode)))
}

func gatewayCodeField(field string) bool {
	return field == "resultCode" || field == "returnReasonCode"
}

func gatewayOrdinarySuccess(code string) bool {
	switch strings.ToUpper(code) {
	case "00", "0", "INFO-00", "NORMAL_SERVICE":
		return true
	}
	return false
}

var gatewayQuotaWordSeparators = strings.NewReplacer("_", " ", "-", " ")

func gatewayQuotaMessage(value string) bool {
	message := strings.Join(strings.Fields(gatewayQuotaWordSeparators.Replace(strings.ToUpper(value))), " ")
	for _, token := range []string{"LIMITED NUMBER OF SERVICE REQUESTS EXCEEDS ERROR", "QUOTA EXCEEDED", "RATE LIMIT EXCEEDED", "TOO MANY REQUESTS"} {
		if strings.Contains(message, token) {
			return true
		}
	}
	return false
}

func (e *verificationGatewayEvidence) observe(node verificationGatewayNode, field, value string, xmlAttribute bool) {
	value = strings.TrimSpace(value)
	if gatewayQuotaMessage(value) {
		e.quota = true
	}
	if !gatewayCodeField(field) {
		if value != "" && (field == "errMsg" || field == "returnAuthMsg") {
			e.explicitFailure = true
		}
		return
	}
	e.count++
	code := gatewayIntegerCode(value)
	switch code {
	case "22", "23", "429":
		e.quota = true
	}
	if e.count == 1 {
		e.code = code
	}
	if value == "" {
		e.invalid = true
	} else if node == gatewayErrorHeader || field == "returnReasonCode" {
		e.explicitFailure = e.explicitFailure || code != "0"
	} else if xmlAttribute && !gatewayOrdinarySuccess(code) {
		// The legacy executor cannot interpret attribute-only result codes.
		e.explicitFailure = true
	}
}

// Normalize exact small integer spellings without rounding or expanding an
// unbounded exponent. Preserve opaque codes for endpoint-specific handling.
func gatewayIntegerCode(value string) string {
	mantissa, exponent := value, int64(0)
	if i := strings.IndexAny(value, "eE"); i >= 0 {
		mantissa = value[:i]
		var err error
		exponent, err = strconv.ParseInt(value[i+1:], 10, 64)
		if err != nil {
			return value
		}
	}
	negative := strings.HasPrefix(mantissa, "-")
	whole, fraction, hasDot := strings.Cut(strings.TrimPrefix(mantissa, "-"), ".")
	if whole == "" || hasDot && fraction == "" || strings.Trim(whole, "0123456789") != "" || strings.Trim(fraction, "0123456789") != "" {
		return value
	}
	digits := whole + fraction
	significant := strings.TrimLeft(digits, "0")
	if significant == "" {
		return "0"
	}
	position := len(whole) - (len(digits) - len(significant))
	significant = strings.TrimRight(significant, "0")
	if exponent < int64(len(significant)-position) || exponent > int64(20-position) {
		return value
	}
	if negative {
		return "-" + significant + strings.Repeat("0", position+int(exponent)-len(significant))
	}
	return significant + strings.Repeat("0", position+int(exponent)-len(significant))
}

// Read in wire order and count every status field, including duplicates. Do not
// stop on ambiguity: a later explicit quota signal has priority over it.
func (e *verificationGatewayEvidence) readJSON(d *json.Decoder, node verificationGatewayNode) {
	if node.requiresCode() {
		defer e.requireScopedCode(e.count)
	}
	start, err := d.Token()
	if err != nil {
		return
	}
	if start == json.Delim('[') && (node == gatewayItems || node == gatewayItem) {
		for d.More() && !e.quota {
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
	for d.More() && !e.quota {
		key, err := d.Token()
		if err != nil {
			e.invalid = true
			return
		}
		field, _ := key.(string)
		var value json.RawMessage
		if d.Decode(&value) != nil {
			e.invalid = true
			return
		}
		if child := node.child(field); child != gatewayUnrecognized {
			e.readJSON(json.NewDecoder(bytes.NewReader(value)), child)
		} else if node.statusField(field) && len(value) > 0 {
			var text string
			if value[0] == '"' {
				_ = json.Unmarshal(value, &text)
			} else if gatewayCodeField(field) && (value[0] == '-' || value[0] >= '0' && value[0] <= '9') {
				text = string(value)
			}
			e.observe(node, field, text, false)
		}
	}
	if !e.quota {
		if _, err := d.Token(); err != nil {
			e.invalid = true
		}
	}
}

func (n verificationGatewayNode) requiresCode() bool {
	return n == gatewayResponse || n == gatewayHeader || n == gatewayService || n == gatewayErrorHeader
}

// Check each required scope independently. A container may get its code from
// its own recognized child (such as response.header), never from a sibling.
// Keep the global count for duplicate detection and continue looking for quota.
func (e *verificationGatewayEvidence) requireScopedCode(previous int) {
	if e.count == previous {
		e.invalid = true
	}
}

func (e *verificationGatewayEvidence) readXML(d *xml.Decoder, start xml.StartElement, node verificationGatewayNode) {
	if node.requiresCode() {
		defer e.requireScopedCode(e.count)
	}
	for _, attr := range start.Attr {
		if attr.Name.Space != "xmlns" && node.statusField(attr.Name.Local) {
			e.observe(node, attr.Name.Local, attr.Value, true)
		}
	}
	for !e.quota {
		token, err := d.Token()
		if err != nil {
			e.invalid = true
			return
		}
		switch t := token.(type) {
		case xml.EndElement:
			return
		case xml.StartElement:
			field := t.Name.Local
			if node.statusField(field) {
				value, err := readVerificationXMLStatus(d, t)
				if err != nil {
					e.invalid = true
					return
				}
				e.observe(node, field, value, false)
			} else if child := node.child(field); child != gatewayUnrecognized {
				e.readXML(d, t, child)
			} else if d.Skip() != nil {
				e.invalid = true
				return
			}
		}
	}
}

func readVerificationXMLStatus(d *xml.Decoder, start xml.StartElement) (string, error) {
	var value strings.Builder
	scalar := true
	for {
		token, err := d.Token()
		if err != nil {
			return "", err
		}
		switch t := token.(type) {
		case xml.CharData:
			value.Write(t)
		case xml.StartElement:
			scalar = false
			if err := d.Skip(); err != nil {
				return "", err
			}
		case xml.EndElement:
			if scalar && t.Name == start.Name {
				return value.String(), nil
			}
			return "", nil
		}
	}
}

// ODcloud is a data.go.kr gateway in the Registry dependency classifier.
func verificationGatewayHost(host string) bool {
	return host == "data.go.kr" || host == "api.odcloud.kr" || strings.HasSuffix(host, ".data.go.kr")
}
