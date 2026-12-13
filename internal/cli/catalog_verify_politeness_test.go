package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/StatPan/datapan-cli/internal/datago"
)

func pacedTestResponse(status int, body, retryAfter string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Retry-After": []string{retryAfter}}}
}

func pacedTestCall(t *testing.T, paced *verificationPacedCandidate, ctx context.Context, method, endpoint string) (int, datago.VerificationResult) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := paced.Do(req)
	status := 0
	if resp != nil {
		status = resp.StatusCode
		resp.Body.Close()
	}
	row := []datago.VerificationResult{{Status: "verified", URL: endpoint, BodyShape: "private-body", Params: map[string]string{"private": "value"}}}
	if err != nil {
		row[0].Status, row[0].Reason = "failed", err.Error()
	}
	paced.finishCandidate(row)
	return status, row[0]
}

func TestVerificationPacerFirst429StopsOnlyTheHost(t *testing.T) {
	for _, tc := range []struct{ method, header, wantHeader string }{
		{http.MethodGet, "0002", "2"},
		{http.MethodHead, "", ""},
		{http.MethodGet, "https://example.test/?secret=abc", ""},
	} {
		t.Run(tc.method+"/"+tc.wantHeader+"/"+tc.header, func(t *testing.T) {
			base := time.Now()
			calls := 0
			p := newVerificationPacer(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Hostname() == "other.test" {
					return pacedTestResponse(200, "ok", ""), nil
				}
				if calls != 1 || req.Method != tc.method {
					t.Fatalf("unexpected same-host request %d, method %s", calls, req.Method)
				}
				return pacedTestResponse(429, `{"response":{"header":{"resultCode":"22"}}}`, tc.header), nil
			}), verificationClock{now: func() time.Time { return base }, wait: func(_ context.Context, d time.Duration) error {
				t.Fatalf("stopped hosts must not wait or retry: %v", d)
				return nil
			}})
			paced := &verificationPacedCandidate{pacer: p}
			ctx := context.Background()
			_, stop := pacedTestCall(t, paced, ctx, tc.method, "https://APIS.Data.Go.Kr:443/secret-path?serviceKey=secret-value")
			_, blocked := pacedTestCall(t, paced, ctx, http.MethodGet, "http://apis.data.go.kr.:8080/private-path")
			other, _ := pacedTestCall(t, paced, ctx, http.MethodGet, "https://other.test/")
			if calls != 2 || other != 200 || stop.Status != "failed" || stop.Reason != verifyHTTP429 || stop.HTTPStatus != 429 || blocked.Status != "skipped" || blocked.Reason != verifyHTTP429 {
				t.Fatalf("calls=%d stop=%+v blocked=%+v other=%d", calls, stop, blocked, other)
			}
			if stop.URL != "" || stop.Params != nil || stop.BodyShape != "" || blocked.URL != "" {
				t.Fatal("pacing failure leaked diagnostic values")
			}
			report := p.report()
			host := report.Hosts[0]
			if report.Attempts != 2 || report.HostCount != 2 || report.Skipped != 1 || host.Host != "apis.data.go.kr" || host.Attempts != 1 || host.HTTP429Responses != 1 || host.RetryAfter != tc.wantHeader || host.StopReason != verifyHTTP429 || host.MinStartSpacingMS != nil {
				t.Fatalf("incorrect physical accounting: %+v", report)
			}
		})
	}
}

func TestVerificationPacerRetryAfterSpacingAndDeadline(t *testing.T) {
	base := time.Now().Add(time.Minute).Truncate(time.Second)
	now := base
	date := base.Add(5 * time.Second).UTC().Format(http.TimeFormat)
	var starts []time.Duration
	p := newVerificationPacer(roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		starts = append(starts, now.Sub(base))
		switch len(starts) {
		case 1:
			return pacedTestResponse(503, "", date), nil
		case 2:
			now = now.Add(250 * time.Millisecond) // count from response, not dispatch
			return pacedTestResponse(200, "ok", "2"), nil
		default:
			return pacedTestResponse(204, "", "garbage-secret-url"), nil
		}
	}), verificationClock{now: func() time.Time { return now }, wait: func(_ context.Context, d time.Duration) error {
		// Wake early: the gate must recheck the clock instead of dispatching.
		now = now.Add(min(d, time.Second))
		return nil
	}})
	paced := &verificationPacedCandidate{pacer: p}
	const endpoint = "https://provider.test/"
	short, cancel := context.WithDeadline(context.Background(), base.Add(3*time.Second))
	defer cancel()
	first, _ := pacedTestCall(t, paced, short, http.MethodGet, endpoint)
	_, blocked := pacedTestCall(t, paced, short, http.MethodGet, endpoint)
	if first != 503 || blocked.Status != "skipped" || blocked.Reason != verifyWaitTimeout || len(starts) != 1 || !now.Equal(base) || p.report().Hosts[0].RetryAfter != date {
		t.Fatalf("should not call or wait beyond the deadline: first=%d blocked=%+v starts=%v now=%v", first, blocked, starts, now.Sub(base))
	}
	status, _ := pacedTestCall(t, paced, context.Background(), http.MethodGet, endpoint)
	recovered, _ := pacedTestCall(t, paced, context.Background(), http.MethodGet, endpoint)
	want := []time.Duration{0, 5 * time.Second, 7250 * time.Millisecond}
	host := p.report().Hosts[0]
	if !reflect.DeepEqual(starts, want) || status != 200 || recovered != 204 || host.StopReason != "" || host.RetryAfter != "2" || host.MinStartSpacingMS == nil || *host.MinStartSpacingMS != 2250 || host.HTTP429Responses != 0 {
		t.Fatalf("wrong non-429 spacing or evidence: starts=%v ordinary=%d recovered=%d report=%+v", starts, status, recovered, host)
	}
	for _, value := range []string{"-1", "+1", "1.5", "https://example.test/?secret=abc"} {
		if got, safe := verificationRetryAt(value, base); !got.IsZero() || safe != "" {
			t.Errorf("malformed Retry-After accepted: %v / %q", got, safe)
		}
	}
	if got, safe := verificationRetryAt("10000000000000000000000000000", base); !got.After(base.Add(100*365*24*time.Hour)) || safe != "" {
		t.Errorf("overflowing Retry-After must delay without copying raw digits: %v / %q", got, safe)
	}
}

func TestVerificationPacerSerializesHostWithoutBlockingAnother(t *testing.T) {
	blocked := make(chan struct{})
	entered := make(chan struct{})
	var firstCount atomic.Int32
	p := newVerificationPacer(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "one.test" && firstCount.Add(1) == 1 {
			close(entered)
			<-blocked
		}
		return pacedTestResponse(200, "ok", ""), nil
	}), liveVerificationClock())
	// Hold the first dispatch open. A second operation for the same host with
	// a cancelled context cannot enter; another host can complete meanwhile.
	first := make(chan error, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, "http://one.test", nil)
		resp, err := (&verificationPacedCandidate{pacer: p}).Do(req)
		closeVerificationResponse(resp)
		first <- err
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, second := pacedTestCall(t, &verificationPacedCandidate{pacer: p}, ctx, http.MethodGet, "http://one.test:80")
	status, _ := pacedTestCall(t, &verificationPacedCandidate{pacer: p}, context.Background(), http.MethodGet, "http://two.test")
	close(blocked)
	if err := <-first; err != nil || status != 200 || second.Status != "failed" || firstCount.Load() != 1 {
		t.Fatalf("per-host gate or cancellation failed: err=%v status=%d second=%+v", err, status, second)
	}
}

func TestVerificationGatewayEnvelopeMixedAndNegativeControls(t *testing.T) {
	for _, tc := range []struct {
		body string
		want verificationGatewaySignal
	}{
		{`{"response":{"header":{"resultCode":"00"}},"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":22}}}`, verificationGatewayQuota},
		{`{"response":{"header":{"resultCode":"00"},"body":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":22}}}}}`, verificationGatewayQuota},
		{`{"response":{"body":{"items":[{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":22}}}]}}}`, verificationGatewayQuota},
		{`<response><body><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>22</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse></body></response>`, verificationGatewayQuota},
		{`<response><body><items><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>22</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse></items></body></response>`, verificationGatewayQuota},
		{`{"response":{"header":{"resultCode":"22"}}}`, verificationGatewayQuota},
		{`{"response":{"header":{"resultCode":"00","resultMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}}}`, verificationGatewayQuota},
		{`{"response":{"header":{"returnReasonCode":"22","returnReasonCode":"00","resultCode":"00"}}}`, verificationGatewayQuota},
		{`{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":"30","returnAuthMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}}}`, verificationGatewayQuota},
		{`<response xmlns:api="urn:synthetic"><header><resultCode>00</resultCode></header><api:cmmMsgHeader><api:returnReasonCode>22</api:returnReasonCode></api:cmmMsgHeader></response>`, verificationGatewayQuota},
		{`<OpenAPI_ServiceResponse><cmmMsgHeader><returnAuthMsg>LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR</returnAuthMsg></cmmMsgHeader></OpenAPI_ServiceResponse>`, verificationGatewayQuota},
		{`{"response":{"header":{"resultCode":"00"},"body":{"items":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":"30"}}}}}}`, verificationGatewayAmbiguous},
		{`<response><header><resultCode>00</resultCode></header><body><items><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>30</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse></items></body></response>`, verificationGatewayAmbiguous},
		{`{"response":{"body":{"returnReasonCode":22}}}`, verificationGatewayAmbiguous},
		{`{"response":{"header":{"resultCode":"00"},"body":{"items":[{"returnReasonCode":22,"resultMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}]}}}`, verificationGatewayNone},
		{`<response><body><items><item><returnReasonCode>22</returnReasonCode><resultMsg>LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR</resultMsg></item></items></body></response>`, verificationGatewayAmbiguous},
		{`{"response":{"header":{"resultCode":"C00"}}}`, verificationGatewayNone},
		{`{"response":{"header":{"resultCode":"30","resultCode":"00","resultMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}}}`, verificationGatewayQuota},
		{`{"response":{"header":{"message":"returnReasonCode: 22"}}}`, verificationGatewayAmbiguous},
		{`{"array":[!,`, verificationGatewayAmbiguous},
	} {
		if got := readVerificationGatewayEnvelope([]byte(tc.body)).signal(); got != tc.want {
			t.Errorf("signal=%v want=%v for %s", got, tc.want, tc.body)
		}
	}
}

func TestCatalogVerifyPolitenessPreservesReportAndStopsGatewayQuota(t *testing.T) {
	root := t.TempDir()
	registry, output := filepath.Join(root, "registry.json"), filepath.Join(root, "verify.json")
	fixture := `[
		{"id":"100","title":"quota","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://api.odcloud.kr/quota?private=hidden-path-value","request_params":[{"name":"serviceKey"}]}]},
		{"id":"101","title":"blocked","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://api.odcloud.kr/blocked","request_params":[{"name":"serviceKey"}]}]},
		{"id":"102","title":"other","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://other.test/available"}]}
	]`
	if err := os.WriteFile(registry, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	var paths []string
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		paths = append(paths, req.URL.Path)
		if req.URL.Hostname() == "other.test" {
			return pacedTestResponse(200, `{"returnReasonCode":22}`, ""), nil
		}
		if req.URL.Query().Get("serviceKey") != "synthetic-key-value" {
			t.Fatal("gateway request lost synthetic auth")
		}
		return pacedTestResponse(200, `{"response":{"header":{"resultCode":"00","resultMsg":"private-body-value"},"body":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":22}}}}}`, ""), nil
	})
	code, stdout, stderr := runTest([]string{"catalog", "verify", "--registry", registry, "--output", output, "--probe-unadapted", "--json"}, fakeEnv{"DATAPAN_DATA_GO_KR_KEY": "synthetic-key-value"}, client)
	if code != exitRequest || stderr != "" || !reflect.DeepEqual(paths, []string{"/quota", "/available"}) {
		t.Fatalf("exit=%d paths=%v stdout=%s stderr=%s", code, paths, stdout, stderr)
	}
	saved, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	validateSchemaBytesForTest(t, compileRepositorySchemaForTest(t, "datapan.verification.v1.schema.json"), saved)
	var payload struct{ Report json.RawMessage }
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatal(err)
	}
	var raw, embedded bytes.Buffer
	if json.Compact(&raw, saved) != nil || json.Compact(&embedded, payload.Report) != nil || raw.String() != embedded.String() {
		t.Fatal("saved and embedded reports differ")
	}
	var report datago.VerificationReport
	if err := json.Unmarshal(saved, &report); err != nil {
		t.Fatal(err)
	}
	if report.Summary.Verified != 0 || report.Summary.Failed != 1 || report.Summary.Skipped != 1 || report.Summary.Unknown != 1 || report.Results[0].Reason != verifyStoppedQuota || report.Results[1].Reason != verifyStoppedQuota || report.Politeness.Attempts != 2 || report.Politeness.Skipped != 1 || report.Politeness.Hosts[0].MinStartSpacingMS != nil {
		t.Fatalf("incorrect catalog report: %s", saved)
	}
	for _, forbidden := range []string{"synthetic-key-value", "hidden-path-value", "private-body-value", "api.odcloud.kr/quota"} {
		if strings.Contains(stdout+string(saved), forbidden) {
			t.Fatal("catalog report leaked throttle evidence")
		}
	}
	merged := mergeVerificationReports([]datago.VerificationReport{report, report}, nil)
	if merged.Politeness != nil {
		t.Fatal("single-run telemetry must not survive merge")
	}
}

func TestCatalogVerifySingleRequestDisablesRedirectsReuseAndHTTP2(t *testing.T) {
	var connections, requests atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.ProtoMajor != 1 {
			t.Error("HTTP/2 could replay a stream outside the pacing gate")
		}
		location := "/redirect?private=secret"
		if r.URL.Path == "/invalid" {
			location = "/redirect?private=%invalid"
		}
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	client := healthSingleRequestClient(server.Client())
	for _, path := range []string{"/valid", "/invalid"} {
		req, _ := http.NewRequest(http.MethodGet, server.URL+path, nil)
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != http.StatusTemporaryRedirect || resp.Header.Get("Location") != "" {
			t.Fatalf("client did not return the original redacted redirect: response=%v err=%v", resp, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	if requests.Load() != 2 || connections.Load() != 2 {
		t.Fatalf("unexpected request or connection reuse: requests=%d connections=%d", requests.Load(), connections.Load())
	}
}

func TestCatalogVerifyPolitenessCoversAdapterProbeAndGateway(t *testing.T) {
	reg := filepath.Join(t.TempDir(), "registry.json")
	fixture := `[
		{"id":"101","title":"a","provider":"data.go.kr","operations":[{"name":"list","endpoint":"http://openapi.q-net.or.kr/api/service/rest/InquiryStatSVC/getGradSiPassList","request_params":[{"name":"serviceKey"},{"name":"baseYY"}]}]},
		{"id":"102","title":"b","provider":"data.go.kr","operations":[{"name":"list","endpoint":"http://openapi.q-net.or.kr/api/service/rest/InquiryStatSVC/getGradSiPassList","request_params":[{"name":"serviceKey"},{"name":"baseYY"}]}]},
		{"id":"103","title":"a","provider":"data.go.kr","operations":[{"name":"list","endpoint":"http://probe.test/busy"}]},
		{"id":"104","title":"b","provider":"data.go.kr","operations":[{"name":"list","endpoint":"http://probe.test/blocked"}]},
		{"id":"105","title":"other","provider":"data.go.kr","operations":[{"name":"list","endpoint":"http://apis.data.go.kr/separate","request_params":[{"name":"serviceKey"}]}]}
	]`
	if err := os.WriteFile(reg, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	var hosts []string
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		host := req.URL.Hostname()
		hosts = append(hosts, host)
		switch host {
		case "openapi.q-net.or.kr":
			return pacedTestResponse(429, "redaction-negative-control", "3600"), nil
		case "probe.test":
			return pacedTestResponse(503, "redaction-negative-control", "3600"), nil
		case "apis.data.go.kr":
			return pacedTestResponse(200, `{"response":{"header":{"resultCode":"00"}}}`, ""), nil
		default:
			t.Fatalf("unexpected dispatch to %s", host)
			return nil, nil
		}
	})
	code, stdout, stderr := runTest([]string{"catalog", "verify", "--registry", reg, "--probe-unadapted", "--timeout", "2s", "--json"}, fakeEnv{"DATAPAN_DATA_GO_KR_KEY": "synthetic-adapter-key"}, client)
	var out struct{ Report datago.VerificationReport }
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatal(err)
	}
	report := out.Report
	if code != exitRequest || stderr != "" || !reflect.DeepEqual(hosts, []string{"openapi.q-net.or.kr", "probe.test", "apis.data.go.kr"}) || report.Summary.Verified != 1 || report.Summary.Failed != 2 || report.Summary.Skipped != 2 || report.Results[0].Reason != verifyHTTP429 || report.Results[1].Reason != verifyHTTP429 || report.Results[3].Reason != verifyWaitTimeout || report.Politeness.Attempts != 3 || report.Politeness.Skipped != 2 {
		t.Fatalf("adapter/probe pacing failed: exit=%d hosts=%v stdout=%s stderr=%s", code, hosts, stdout, stderr)
	}
	if strings.Contains(stdout, "synthetic-adapter-key") || strings.Contains(stdout, "redaction-negative-control") {
		t.Fatal("adapter/probe report leaked provider values")
	}
}

type verificationTestTransport func(*http.Request) (*http.Response, error)

func (f verificationTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCatalogVerifyPolitenessCommand(t *testing.T) {
	const good = `{"response":{"header":{"resultCode":"00"}}}`
	const quotaMessage = `{"response":{"header":{"resultCode":"00","resultMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}}}`
	const jsonQuota = `{"response":{"header":{"resultCode":"00"},"body":{"items":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":22}}}}}}`
	const xmlQuota = `<response><header><resultCode>00</resultCode></header><body><items><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>22</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse></items></body></response>`
	const jsonError = `{"response":{"header":{"resultCode":"00"},"body":{"items":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":"30","errMsg":"private-body-value"}}}}}}`
	const xmlError = `<response><header><resultCode>00</resultCode></header><body><items><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>30</returnReasonCode><errMsg>private-body-value</errMsg></cmmMsgHeader></OpenAPI_ServiceResponse></items></body></response>`
	const bareItem = `<response><header><resultCode>00</resultCode></header><body><items><item><returnReasonCode>22</returnReasonCode></item></items></body></response>`
	for _, tc := range []struct {
		name, body, retryAfter, safeHeader, rowReason, stop string
		status, minGapMS                                    int
	}{
		{"429 without header", "private-body-value", "", "", verifyHTTP429, verifyHTTP429, 429, 0},
		{"429 with header", quotaMessage, "3600", "3600", verifyHTTP429, verifyHTTP429, 429, 0},
		{"JSON quota in items", jsonQuota, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"XML quota in items", xmlQuota, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"XML quota in header attribute", `<response><header returnReasonCode="22"><resultCode>00</resultCode></header></response>`, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"attribute-only XML 30", `<response><header resultCode="30"/></response>`, "", "", verifyGatewayError, "", 200, 1000},
		{"decimal JSON quota", `{"response":{"header":{"resultCode":"00","returnReasonCode":22.0}}}`, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"exponent JSON quota", `{"response":{"header":{"resultCode":"00","returnReasonCode":2.2e1}}}`, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"body quota code 23", `<response><header><resultCode>23</resultCode></header></response>`, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"body quota code 429", `{"response":{"header":{"resultCode":4.29e2}}}`, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"quota wording dominates malformed status", `{"response":{"header":{"resultCode":{},"resultMsg":"Too many requests: private-body-value"}}}`, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"near quota does not stop host", `{"response":{"header":{"resultCode":"00","returnReasonCode":22.000000000000001}}}`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"duplicate null result code", `{"response":{"header":{"resultCode":"30","resultCode":null}}}`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"gateway status missing", `{"response":{"header":{"resultMsg":"private-body-value"}}}`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"JSON root message-only gateway status", `{"resultMsg":"SERVICE_KEY_IS_NOT_REGISTERED_ERROR private-body-value"}`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"JSON root message cannot borrow nested code", `{"response":{"header":{"resultCode":"00"}},"resultMsg":"INVALID_REQUEST_PARAMETER_ERROR private-body-value"}`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"XML root message-only gateway status", `<resultMsg>SERVICE_KEY_IS_NOT_REGISTERED_ERROR private-body-value</resultMsg>`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"XML response message cannot borrow nested code", `<response><resultMsg>INVALID_REQUEST_PARAMETER_ERROR private-body-value</resultMsg><header resultCode="00"/></response>`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"XML root quota message dominates missing code", `<resultMsg>Too many requests: private-body-value</resultMsg>`, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"JSON explicit error message overrides success", `{"resultCode":"00","resultMsg":"SERVICE_KEY_IS_NOT_REGISTERED_ERROR private-body-value"}`, "", "", verifyGatewayError, "", 200, 1000},
		{"XML explicit error message overrides success", `<response><header resultCode="00"><resultMsg>INVALID_REQUEST_PARAMETER_ERROR private-body-value</resultMsg></header></response>`, "", "", verifyGatewayError, "", 200, 1000},
		{"JSON sibling success cannot mask missing gateway code", `{"response":{"header":{"resultCode":"00"},"body":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"resultMsg":"SERVICE_KEY_IS_NOT_REGISTERED_ERROR private-body-value"}}}}}`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"XML sibling success cannot mask missing gateway code", `<response><body><OpenAPI_ServiceResponse><cmmMsgHeader><resultMsg>SERVICE_KEY_IS_NOT_REGISTERED_ERROR private-body-value</resultMsg></cmmMsgHeader></OpenAPI_ServiceResponse></body><header><resultCode>00</resultCode></header></response>`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"XML sibling quota overrides missing gateway code", `<response><header/><body><OpenAPI_ServiceResponse><cmmMsgHeader returnReasonCode="22"/></OpenAPI_ServiceResponse></body></response>`, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"quota result message", quotaMessage, "", "", verifyStoppedQuota, verifyStoppedQuota, 200, 0},
		{"JSON mixed code 30", jsonError, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"JSON conflicting envelope codes", `{"resultCode":"00","response":{"header":{"resultCode":"30"}}}`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"JSON duplicate result code", `{"response":{"header":{"resultCode":"30","resultCode":"00"}}}`, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"XML bare item attribute not a quota signal", `<response><header><resultCode>00</resultCode></header><body><items><item returnReasonCode="22"/></items></body></response>`, "", "", "", "", 200, 1000},
		{"XML mixed code 30", xmlError, "", "", verifyGatewayAmbiguous, "", 200, 1000},
		{"bare XML item not a quota signal", bareItem, "", "", "", "", 200, 1000},
		{"ordinary JSON row messages do not trigger gateway status", `{"data":[{"resultMsg":"SERVICE_KEY_IS_NOT_REGISTERED_ERROR"}]}`, "", "", "", "", 200, 1000},
		{"normal JSON result message with its own code", `{"resultCode":"00","resultMsg":"OK"}`, "", "", "", "", 200, 1000},
		{"redirect with non-429 retry-after", "private-body-value", "2", "2", "HTTP 307", "", 307, 2000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			registry := filepath.Join(t.TempDir(), "registry.json")
			fixture := `[
				{"id":"100","title":"first","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://api.odcloud.kr/first?private=private-query-value","request_params":[{"name":"serviceKey"}]}]},
				{"id":"101","title":"next","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://api.odcloud.kr/next","request_params":[{"name":"serviceKey"}]}]}
			]`
			if err := os.WriteFile(registry, []byte(fixture), 0600); err != nil {
				t.Fatal(err)
			}
			var starts []time.Time
			client := &http.Client{Transport: verificationTestTransport(func(req *http.Request) (*http.Response, error) {
				starts = append(starts, time.Now())
				wantPath := "/first"
				if len(starts) == 2 {
					wantPath = "/next"
				}
				if req.URL.Hostname() != "api.odcloud.kr" || req.URL.Path != wantPath || len(starts) > 2 {
					return nil, fmt.Errorf("unexpected request %d or redirect target", len(starts))
				}
				if req.URL.Query().Get("serviceKey") != "synthetic-command-key" {
					t.Error("missing synthetic credential")
				}
				if len(starts) == 2 {
					return pacedTestResponse(200, good, ""), nil
				}
				resp := pacedTestResponse(tc.status, tc.body, tc.retryAfter)
				if tc.status == 307 {
					resp.Header.Set("Location", "https://redirect.invalid/private-location-value")
				}
				return resp, nil
			})}
			code, stdout, stderr := runTest([]string{"catalog", "verify", "--registry", registry, "--timeout", "6s", "--json"}, fakeEnv{"DATAPAN_DATA_GO_KR_KEY": "synthetic-command-key"}, client)
			var out struct{ Report datago.VerificationReport }
			if err := json.Unmarshal([]byte(stdout), &out); err != nil {
				t.Fatal(err)
			}
			report := out.Report
			if len(report.Results) != 2 || report.Politeness == nil || len(report.Politeness.Hosts) != 1 || stderr != "" {
				t.Fatalf("invalid receipt exit=%d: %s %s", code, stdout, stderr)
			}
			first, next, host := report.Results[0], report.Results[1], report.Politeness.Hosts[0]
			wantExit, wantFirst, wantNext := exitOK, "verified", "verified"
			wantAttempts, want429, wantSkipped := 2, 0, 0
			if tc.rowReason != "" {
				wantExit, wantFirst = exitRequest, "failed"
			}
			if tc.stop != "" {
				wantAttempts, wantSkipped, wantNext = 1, 1, "skipped"
			}
			if tc.status == 429 {
				want429 = 1
			}
			if code != wantExit || first.Status != wantFirst || first.Reason != tc.rowReason || first.HTTPStatus != tc.status || next.Status != wantNext || (tc.stop != "" && next.Reason != tc.stop) || len(starts) != wantAttempts || host.Attempts != wantAttempts || host.Skipped != wantSkipped || host.HTTP429Responses != want429 || host.StopReason != tc.stop || host.RetryAfter != tc.safeHeader {
				t.Fatalf("wrong command behavior exit=%d calls=%d: %s", code, len(starts), stdout)
			}
			if tc.minGapMS > 0 && (host.MinStartSpacingMS == nil || *host.MinStartSpacingMS < int64(tc.minGapMS) || starts[1].Sub(starts[0]) < time.Duration(tc.minGapMS)*time.Millisecond) {
				t.Fatalf("physical spacing not enforced or recorded: starts=%v host=%+v", starts, host)
			}
			for _, forbidden := range []string{"synthetic-command-key", "private-body-value", "private-location-value"} {
				if strings.Contains(stdout+stderr, forbidden) {
					t.Fatalf("report exposed %s", forbidden)
				}
			}
			if (tc.stop != "" || (tc.rowReason == verifyGatewayError || tc.rowReason == verifyGatewayAmbiguous)) && (first.URL != "" || strings.Contains(stdout, "private-query-value")) {
				t.Fatal("gateway error or stop exposed request URL")
			}
		})
	}
}

func TestVerificationPacerConcurrentSkipAccounting(t *testing.T) {
	const endpoint = "https://provider.test/stopped"
	var dispatched atomic.Int32
	p := newVerificationPacer(roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		dispatched.Add(1)
		return pacedTestResponse(429, "", ""), nil
	}), liveVerificationClock())
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, first := pacedTestCall(t, &verificationPacedCandidate{pacer: p}, context.Background(), http.MethodGet, endpoint)
	if first.Reason != verifyHTTP429 || first.Status != "failed" {
		t.Fatalf("unexpected first result: %+v", first)
	}
	const workers, skipsPerWorker = 8, 10
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			candidate := &verificationPacedCandidate{pacer: p}
			for range skipsPerWorker {
				_, err := candidate.Do(req.Clone(context.Background()))
				rows := []datago.VerificationResult{{}}
				candidate.finishCandidate(rows)
				if err == nil || rows[0].Status != "skipped" || rows[0].Reason != verifyHTTP429 {
					t.Errorf("unexpected skip: %v, %+v", err, rows[0])
				}
				_ = p.report() // snapshot while other candidates update the counters
			}
		})
	}
	wg.Wait()
	report := p.report()
	if dispatched.Load() != 1 || report.Attempts != 1 || report.Skipped != workers*skipsPerWorker || report.Hosts[0].Skipped != report.Skipped {
		t.Fatalf("bad concurrent accounting: dispatches=%d report=%+v", dispatched.Load(), report)
	}
}
