package cli

import (
	"fmt"
	"testing"
)

func TestVerificationGatewayStructuralSignalMatrix(t *testing.T) {
	placements := []struct {
		name, bare, duplicate, item string
	}{
		{"JSON response header", `{"response":{"header":{"resultCode":%s}}}`, `{"response":{"header":{"resultCode":%s,"resultCode":%s}}}`, `{"response":{"header":{"resultCode":"00"},"body":{"items":[{"resultCode":%s}]}}}`},
		{"JSON named items envelope", `{"response":{"body":{"items":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":%s}}}}}}`, `{"response":{"header":{"resultCode":%s},"body":{"items":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":%s}}}}}}`, ""},
		{"XML elements", `<response><header><resultCode>%s</resultCode></header></response>`, `<response><header><resultCode>%s</resultCode><resultCode>%s</resultCode></header></response>`, `<response><header><resultCode>00</resultCode></header><body><items><item><resultCode>%s</resultCode></item></items></body></response>`},
		{"XML attributes", `<OpenAPI_ServiceResponse><cmmMsgHeader returnReasonCode="%s"/></OpenAPI_ServiceResponse>`, `<response><header resultCode="%s"><returnReasonCode>%s</returnReasonCode></header></response>`, `<response><header><resultCode>00</resultCode></header><body><items><item resultCode="%s"/></items></body></response>`},
	}
	for _, p := range placements {
		t.Run(p.name, func(t *testing.T) {
			check := func(want verificationGatewaySignal, format string, args ...any) {
				t.Helper()
				body := fmt.Sprintf(format, args...)
				if got := readVerificationGatewayEnvelope([]byte(body)).signal(); got != want {
					t.Errorf("%s: signal %v, want %v", body, got, want)
				}
			}
			for _, token := range []string{"22", "22.0000", "2.2e1", "0.0022E+4", "23", "230e-1", "429", "4.29e2"} {
				check(verificationGatewayQuota, p.bare, token)
				check(verificationGatewayQuota, p.duplicate, "0", token)
				check(verificationGatewayQuota, p.duplicate, token, "30")
				if p.item != "" {
					check(verificationGatewayNone, p.item, token)
				}
			}
			for _, token := range []string{"30", "3.0e1", "22.000000000000000000001", "21.999999999999999999999", "22e99999999999999999999999"} {
				check(verificationGatewayAmbiguous, p.duplicate, "0", token)
			}
			check(verificationGatewayAmbiguous, p.duplicate, "0", "0")
		})
	}
	for _, body := range []string{
		`{"header":{"resultCode":null,"resultMsg":"  limited_number_of_service_requests_exceeds_error "}}`,
		`{"header":{"resultCode":[],"errMsg":"Gateway: quota exceeded; retry later"}}`,
		`<response><header><resultCode/><resultMsg>Too many requests</resultMsg></header></response>`,
		`<OpenAPI_ServiceResponse><cmmMsgHeader returnAuthMsg="RATE-LIMIT EXCEEDED"/></OpenAPI_ServiceResponse>`,
	} {
		if got := readVerificationGatewayEnvelope([]byte(body)).signal(); got != verificationGatewayQuota {
			t.Errorf("quota wording lost to missing or malformed code: %s", body)
		}
	}
	for _, body := range []string{
		`{"response":{"header":{"resultCode":{},"resultCode":0}}}`,
		`{"response":{"header":{"resultCode":false}}}`,
		`{"response":{"header":{"resultCode":" "}}}`,
		`{"response":{"header":{}}}`,
		`<response><header><resultCode><other>00</other></resultCode></header></response>`,
		`<response><header resultCode="0"><resultCode>0</resultCode></header></response>`,
	} {
		if got := readVerificationGatewayEnvelope([]byte(body)).signal(); got != verificationGatewayAmbiguous {
			t.Errorf("missing, duplicate, or malformed status not rejected: %s", body)
		}
	}
}
