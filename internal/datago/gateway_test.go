package datago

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
			check := func(want GatewaySignal, format string, args ...any) {
				t.Helper()
				body := fmt.Sprintf(format, args...)
				if got := readVerificationGatewayEnvelope([]byte(body)).signal(); got != want {
					t.Errorf("%s: signal %v, want %v", body, got, want)
				}
			}
			for _, token := range []string{"22", "22.0000", "2.2e1", "0.0022E+4", "23", "230e-1", "429", "4.29e2"} {
				check(GatewayQuota, p.bare, token)
				check(GatewayQuota, p.duplicate, "0", token)
				check(GatewayQuota, p.duplicate, token, "30")
				if p.item != "" {
					check(GatewayNone, p.item, token)
				}
			}
			for _, token := range []string{"30", "3.0e1", "22.000000000000000000001", "21.999999999999999999999", "22e99999999999999999999999"} {
				check(GatewayAmbiguous, p.duplicate, "0", token)
			}
			check(GatewayAmbiguous, p.duplicate, "0", "0")
		})
	}
	for _, body := range []string{
		`{"header":{"resultCode":null,"resultMsg":"  limited_number_of_service_requests_exceeds_error "}}`,
		`{"header":{"resultCode":[],"errMsg":"Gateway: quota exceeded; retry later"}}`,
		`<response><header><resultCode/><resultMsg>Too many requests</resultMsg></header></response>`,
		`<OpenAPI_ServiceResponse><cmmMsgHeader returnAuthMsg="RATE-LIMIT EXCEEDED"/></OpenAPI_ServiceResponse>`,
	} {
		if got := readVerificationGatewayEnvelope([]byte(body)).signal(); got != GatewayQuota {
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
		if got := readVerificationGatewayEnvelope([]byte(body)).signal(); got != GatewayAmbiguous {
			t.Errorf("missing, duplicate, or malformed status not rejected: %s", body)
		}
	}
}

func TestVerificationGatewayRequiresCodeInEachEnvelopeScope(t *testing.T) {
	formats := []struct {
		name, response, success, quota, bareHeader, emptyService, emptyErrorHeader, messageOnly string
	}{
		{"JSON", `{"response":{%s}}`, `"header":{"resultCode":"00"}`, `"header":{"returnReasonCode":22.0}`, `"header":{}`, `"body":{"OpenAPI_ServiceResponse":{}}`, `"body":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{}}}`, `"body":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"resultMsg":"SERVICE_KEY_IS_NOT_REGISTERED_ERROR"}}}`},
		{"XML", `<response>%s</response>`, `<header resultCode="00"/>`, `<header returnReasonCode="22.0"/>`, `<header/>`, `<body><OpenAPI_ServiceResponse/></body>`, `<body><OpenAPI_ServiceResponse><cmmMsgHeader/></OpenAPI_ServiceResponse></body>`, `<body><OpenAPI_ServiceResponse><cmmMsgHeader><resultMsg>SERVICE_KEY_IS_NOT_REGISTERED_ERROR</resultMsg></cmmMsgHeader></OpenAPI_ServiceResponse></body>`},
	}
	for _, f := range formats {
		t.Run(f.name, func(t *testing.T) {
			check := func(want GatewaySignal, body string) {
				t.Helper()
				if got := readVerificationGatewayEnvelope([]byte(body)).signal(); got != want {
					t.Errorf("%s: signal %v, want %v", body, got, want)
				}
			}
			separator := ""
			if f.name == "JSON" {
				separator = ","
			}
			check(GatewayNone, fmt.Sprintf(f.response, f.success))
			for _, missing := range []string{f.bareHeader, f.emptyService, f.emptyErrorHeader, f.messageOnly} {
				for _, pair := range [][2]string{{missing, f.success}, {f.success, missing}, {missing, missing}} {
					check(GatewayAmbiguous, fmt.Sprintf(f.response, pair[0]+separator+pair[1]))
				}
				for _, pair := range [][2]string{{missing, f.quota}, {f.quota, missing}} {
					check(GatewayQuota, fmt.Sprintf(f.response, pair[0]+separator+pair[1]))
				}
			}
		})
	}
	for _, body := range []string{
		`{"response":{},"resultCode":"00"}`,
		`{"resultCode":"00","OpenAPI_ServiceResponse":{"cmmMsgHeader":{}}}`,
		`<response resultCode="00"><header/></response>`,
	} {
		if got := readVerificationGatewayEnvelope([]byte(body)).signal(); got != GatewayAmbiguous {
			t.Errorf("code outside required scope masked omission: %s", body)
		}
	}
	for _, body := range []string{
		`{"response":{"body":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":"00"}}}}}`,
		`<response><body><OpenAPI_ServiceResponse><cmmMsgHeader returnReasonCode="00"/></OpenAPI_ServiceResponse></body></response>`,
	} {
		if got := readVerificationGatewayEnvelope([]byte(body)).signal(); got != GatewayNone {
			t.Errorf("valid code in recognized child did not satisfy its enclosing scope: %s", body)
		}
	}
}
func TestVerificationGatewayEnvelopeMixedAndNegativeControls(t *testing.T) {
	for _, tc := range []struct {
		body string
		want GatewaySignal
	}{
		{`{"response":{"header":{"resultCode":"00"}},"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":22}}}`, GatewayQuota},
		{`{"response":{"header":{"resultCode":"00"},"body":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":22}}}}}`, GatewayQuota},
		{`{"response":{"body":{"items":[{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":22}}}]}}}`, GatewayQuota},
		{`<response><body><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>22</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse></body></response>`, GatewayQuota},
		{`<response><body><items><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>22</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse></items></body></response>`, GatewayQuota},
		{`{"response":{"header":{"resultCode":"22"}}}`, GatewayQuota},
		{`{"response":{"header":{"resultCode":"00","resultMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}}}`, GatewayQuota},
		{`{"response":{"header":{"returnReasonCode":"22","returnReasonCode":"00","resultCode":"00"}}}`, GatewayQuota},
		{`{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":"30","returnAuthMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}}}`, GatewayQuota},
		{`<response xmlns:api="urn:synthetic"><header><resultCode>00</resultCode></header><api:cmmMsgHeader><api:returnReasonCode>22</api:returnReasonCode></api:cmmMsgHeader></response>`, GatewayQuota},
		{`<OpenAPI_ServiceResponse><cmmMsgHeader><returnAuthMsg>LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR</returnAuthMsg></cmmMsgHeader></OpenAPI_ServiceResponse>`, GatewayQuota},
		{`{"response":{"header":{"resultCode":"00"},"body":{"items":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":"30"}}}}}}`, GatewayAmbiguous},
		{`<response><header><resultCode>00</resultCode></header><body><items><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>30</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse></items></body></response>`, GatewayAmbiguous},
		{`{"response":{"body":{"returnReasonCode":22}}}`, GatewayAmbiguous},
		{`{"response":{"header":{"resultCode":"00"},"body":{"items":[{"returnReasonCode":22,"resultMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}]}}}`, GatewayNone},
		{`<response><body><items><item><returnReasonCode>22</returnReasonCode><resultMsg>LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR</resultMsg></item></items></body></response>`, GatewayAmbiguous},
		{`{"response":{"header":{"resultCode":"C00"}}}`, GatewayNone},
		{`{"response":{"header":{"resultCode":"30","resultCode":"00","resultMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}}}`, GatewayQuota},
		{`{"response":{"header":{"message":"returnReasonCode: 22"}}}`, GatewayAmbiguous},
		{`{"array":[!,`, GatewayAmbiguous},
	} {
		if got := readVerificationGatewayEnvelope([]byte(tc.body)).signal(); got != tc.want {
			t.Errorf("signal=%v want=%v for %s", got, tc.want, tc.body)
		}
	}
}
