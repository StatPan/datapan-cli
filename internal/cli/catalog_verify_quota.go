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

// Inspect the same bounded body the regular gateway executor can consume,
// before normal response classification can mistake mixed envelopes for success.
func inspectVerificationQuota(resp *http.Response) (bool, error) {
	if resp.Body == nil {
		return false, errors.New("provider response body is missing")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCallResponseBytes+1))
	_ = resp.Body.Close()
	resp.Body = nil
	if verificationQuotaEnvelope(data) {
		return true, nil
	}
	if err != nil {
		return false, errors.New("provider response read failed")
	}
	if int64(len(data)) > maxCallResponseBytes {
		return false, errors.New("provider response exceeds local response ceiling")
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	return false, nil
}

func verificationQuotaEnvelope(body []byte) bool {
	body = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte("\xef\xbb\xbf")))
	if len(body) == 0 {
		return false
	}
	switch body[0] {
	case '{':
		d := json.NewDecoder(bytes.NewReader(body))
		quota, _ := verificationJSONQuota(d, 0, false)
		return quota
	case '<':
		d := xml.NewDecoder(bytes.NewReader(body))
		for {
			token, err := d.Token()
			if err != nil {
				return false
			}
			if root, ok := token.(xml.StartElement); ok {
				if !verificationQuotaContainer(root.Name.Local) {
					return false
				}
				quota, _ := verificationXMLQuota(d, 0, false)
				return quota
			}
		}
	}
	return false
}

// Walk gateway envelope containers only, never arbitrary data rows. Read keys
// in wire order so a duplicate field or a success code cannot mask a throttle.
func verificationJSONQuota(d *json.Decoder, depth int, serviceEnvelopeOnly bool) (bool, error) {
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return false, err
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return false, err
		}
		field, _ := key.(string)
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return false, err
		}
		if descendVerificationQuota(field, depth, serviceEnvelopeOnly) && len(value) > 0 && value[0] == '{' {
			if quota, _ := verificationJSONQuota(json.NewDecoder(bytes.NewReader(value)), depth+1, field == "body"); quota {
				return true, nil
			}
		}
		if !serviceEnvelopeOnly && verificationQuotaField(field) {
			code := string(value)
			if len(value) > 0 && value[0] == '"' {
				_ = json.Unmarshal(value, &code)
			}
			if verificationQuotaValue(field, code) {
				return true, nil
			}
		}
	}
	_, err = d.Token()
	return false, err
}

func verificationXMLQuota(d *xml.Decoder, depth int, serviceEnvelopeOnly bool) (bool, error) {
	for {
		token, err := d.Token()
		if err != nil {
			return false, err
		}
		switch t := token.(type) {
		case xml.EndElement:
			return false, nil
		case xml.StartElement:
			if !serviceEnvelopeOnly && verificationQuotaField(t.Name.Local) {
				var value string
				if err := d.DecodeElement(&value, &t); err != nil {
					return false, err
				}
				if verificationQuotaValue(t.Name.Local, value) {
					return true, nil
				}
			} else if descendVerificationQuota(t.Name.Local, depth, serviceEnvelopeOnly) {
				if quota, err := verificationXMLQuota(d, depth+1, t.Name.Local == "body"); quota || err != nil {
					return quota, err
				}
			} else if err := d.Skip(); err != nil {
				return false, err
			}
		}
	}
}

func verificationQuotaContainer(field string) bool {
	return field == "OpenAPI_ServiceResponse" || field == "response" || field == "cmmMsgHeader" || field == "header"
}

// ODcloud is a data.go.kr gateway in the Registry dependency classifier.
func verificationQuotaHost(host string) bool {
	return host == "data.go.kr" || host == "api.odcloud.kr" || strings.HasSuffix(host, ".data.go.kr")
}

func verificationQuotaField(field string) bool {
	return field == "returnReasonCode" || field == "returnAuthMsg" || field == "errMsg" || field == "resultMsg"
}

func verificationQuotaValue(field, value string) bool {
	value = strings.TrimSpace(value)
	return (field == "returnReasonCode" && value == "22") || (verificationQuotaField(field) && value == verificationQuotaCode)
}

func descendVerificationQuota(field string, depth int, serviceEnvelopeOnly bool) bool {
	if depth >= 4 {
		return false
	}
	if serviceEnvelopeOnly {
		return field == "OpenAPI_ServiceResponse"
	}
	// Some gateways nest the named error envelope in a success response's
	// body. Never read bare status fields or item rows inside that body.
	return verificationQuotaContainer(field) || (depth <= 1 && field == "body")
}
