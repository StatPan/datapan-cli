package datago

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

type GatewaySignal int

// Stronger signals win independently of field order. In particular, a quota
// stop takes precedence over any other gateway failure in the same response.
const (
	GatewayNone GatewaySignal = iota
	GatewayFailure
	GatewayAmbiguous
	GatewayQuota
)

// Inspect the same bounded body the regular executor can consume, before its
// normal classifier can mistake a mixed success/error envelope for success.
func InspectVerificationGateway(resp *http.Response, endpoint string, maxCallResponseBytes int64) (GatewaySignal, error) {
	if resp.Body == nil {
		return GatewayNone, errors.New("provider response body is missing")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCallResponseBytes+1))
	_ = resp.Body.Close()
	resp.Body = nil
	evidence := readVerificationGatewayEnvelope(data)
	signal := evidence.signal()
	if signal == GatewayQuota || signal != GatewayNone && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return signal, nil
	}
	if err != nil {
		return GatewayNone, errors.New("provider response read failed")
	}
	if int64(len(data)) > maxCallResponseBytes {
		return GatewayNone, errors.New("provider response exceeds local response ceiling")
	}
	if evidence.count == 1 && !gatewayOrdinarySuccess(evidence.code) && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// Bind legacy success to the single scoped code. The legacy parser
		// can ignore XML attributes or select fields outside the envelope.
		ok, _, _, status := ClassifyEndpointResponse(endpoint, resp.StatusCode, resp.Header.Get("Content-Type"), data)
		if ok && !evidence.matchesLegacy(status) {
			return GatewayFailure, nil
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	return GatewayNone, nil
}

func readVerificationGatewayEnvelope(body []byte) verificationGatewayEvidence {
	return readGatewayEnvelope(body, false)
}

func readGatewayEnvelope(body []byte, list bool) verificationGatewayEvidence {
	body = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte("\xef\xbb\xbf")))
	evidence := verificationGatewayEvidence{list: list}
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
				field := evidence.field(root.Name.Local)
				if list && root.Name.Local == "error" {
					field = "header"
				}
				switch node := gatewayDocument.child(field); {
				case gatewayDocument.statusField(field):
					value, err := readVerificationXMLStatus(d, root)
					evidence.observe(gatewayDocument, field, value, false)
					evidence.invalid = evidence.invalid || err != nil || !gatewayCodeField(field)
				case node != gatewayUnrecognized:
					evidence.readXML(d, root, node)
				default:
					return evidence
				}
				if !evidence.quota && !evidence.invalid {
					evidence.invalid = !validVerificationXMLTail(d)
				}
				break
			}
		}
	}
	return evidence
}

func validVerificationXMLTail(d *xml.Decoder) bool {
	for {
		tail, err := d.Token()
		if err != nil {
			return err == io.EOF
		}
		switch t := tail.(type) {
		case xml.Comment, xml.ProcInst:
		case xml.CharData:
			if len(bytes.TrimSpace(t)) != 0 {
				return false
			}
		default:
			return false
		}
	}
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
	list            bool
	quota           bool
	invalid         bool
	explicitFailure bool
	count           int
	code            string
}

func (e verificationGatewayEvidence) signal() GatewaySignal {
	switch {
	case e.quota:
		return GatewayQuota
	case e.invalid, e.count > 1:
		return GatewayAmbiguous
	case e.explicitFailure:
		return GatewayFailure
	default:
		return GatewayNone
	}
}

func (e verificationGatewayEvidence) matchesLegacy(status *ProviderStatus) bool {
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

func gatewayStatusWords(value string) string {
	return strings.Join(strings.Fields(gatewayQuotaWordSeparators.Replace(strings.ToUpper(value))), " ")
}

func gatewayQuotaMessage(message string) bool {
	for _, token := range []string{"LIMITED NUMBER OF SERVICE REQUESTS EXCEEDS ERROR", "QUOTA EXCEEDED", "RATE LIMIT EXCEEDED", "TOO MANY REQUESTS"} {
		if strings.Contains(message, token) {
			return true
		}
	}
	return false
}

// Match explicit failure wording, not arbitrary provider success messages.
func gatewayErrorMessage(message string) bool {
	for _, token := range []string{"SERVICE KEY IS NOT REGISTERED", "INVALID REQUEST PARAMETER", "SERVICE ACCESS DENIED", "ACCESS DENIED", "UNAUTHORIZED", "SERVICE ERROR", "APPLICATION ERROR", "UNKNOWN ERROR", "INTERNAL SERVER ERROR"} {
		if message == token || strings.HasPrefix(message, token+" ") || strings.HasPrefix(message, token+".") || strings.HasPrefix(message, token+":") {
			return true
		}
	}
	return false
}

func (e *verificationGatewayEvidence) observe(node verificationGatewayNode, field, value string, xmlAttribute bool) {
	value = strings.TrimSpace(value)
	words := gatewayStatusWords(value)
	if gatewayQuotaMessage(words) || e.list && listThrottleWords(words) {
		e.quota = true
	}
	if !gatewayCodeField(field) {
		if value != "" && (field == "errMsg" || field == "returnAuthMsg" || gatewayErrorMessage(words)) {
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
	scope := verificationGatewayScope{before: e.count}
	defer e.finishScope(node, &scope)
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
		field = e.field(field)
		var value json.RawMessage
		if d.Decode(&value) != nil {
			e.invalid = true
			return
		}
		if e.list && field == "errMsg" && len(value) > 0 && value[0] == '{' {
			field = "header"
		}
		if child := node.child(field); child != gatewayUnrecognized {
			e.readJSON(json.NewDecoder(bytes.NewReader(value)), child)
		} else if node.statusField(field) && len(value) > 0 {
			scope.record(field)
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

type verificationGatewayScope struct {
	before        int
	code, message bool
}

func (s *verificationGatewayScope) record(field string) {
	if gatewayCodeField(field) {
		s.code = true
	} else {
		s.message = true
	}
}

// A container with no direct status can delegate to a recognized child, but
// direct status messages require a code in that same scope. This also applies
// to a JSON root with gateway fields, without requiring a code on ordinary data.
func (e *verificationGatewayEvidence) finishScope(node verificationGatewayNode, scope *verificationGatewayScope) {
	if (scope.message && !scope.code) || (node.requiresCode() && e.count == scope.before) {
		e.invalid = true
	}
}

func (e *verificationGatewayEvidence) readXML(d *xml.Decoder, start xml.StartElement, node verificationGatewayNode) {
	scope := verificationGatewayScope{before: e.count}
	defer e.finishScope(node, &scope)
	for _, attr := range start.Attr {
		attr.Name.Local = e.field(attr.Name.Local)
		if attr.Name.Space != "xmlns" && node.statusField(attr.Name.Local) {
			scope.record(attr.Name.Local)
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
		case xml.CharData:
			if e.list && (node == gatewayHeader || node == gatewayResponse) {
				words := gatewayStatusWords(string(t))
				if gatewayQuotaMessage(words) || listThrottleWords(words) {
					e.quota = true
				}
			}
		case xml.EndElement:
			return
		case xml.StartElement:
			field := e.field(t.Name.Local)
			if e.list && t.Name.Local == "error" && node == gatewayResponse {
				field = "header"
			}
			if node.statusField(field) {
				value, err := readVerificationXMLStatus(d, t)
				if err != nil {
					e.invalid = true
					return
				}
				scope.record(field)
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
