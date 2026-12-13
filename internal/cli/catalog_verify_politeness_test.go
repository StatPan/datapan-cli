package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestVerificationPacerSpacesPhysicalAttemptsAndStopsOnlyTheHost(t *testing.T) {
	base := time.Now().Truncate(time.Second)
	now := base
	var starts []time.Duration
	p := newVerificationPacer(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "other.test" {
			return pacedTestResponse(200, "ok", ""), nil
		}
		starts = append(starts, now.Sub(base))
		switch len(starts) {
		case 1:
			now = now.Add(250 * time.Millisecond) // response takes longer than dispatch
			return pacedTestResponse(429, "private-throttle", "2"), nil
		case 2:
			return pacedTestResponse(429, "private-throttle", "99"), nil
		default:
			t.Fatal("stopped host received another physical request")
			return nil, nil
		}
	}), verificationClock{now: func() time.Time { return now }, wait: func(_ context.Context, d time.Duration) error {
		// Deliberately wake early once: the gate must recheck the clock.
		if d > time.Second {
			d = time.Second
		}
		now = now.Add(d)
		return nil
	}})
	paced := &verificationPacedCandidate{pacer: p}
	ctx := context.Background()
	_, stop := pacedTestCall(t, paced, ctx, http.MethodGet, "https://Provider.Test:443/secret-path?serviceKey=secret-value")
	_, blocked := pacedTestCall(t, paced, ctx, http.MethodGet, "http://provider.test.:8080/private-path")
	other, _ := pacedTestCall(t, paced, ctx, http.MethodGet, "https://other.test/")
	wantStarts := []time.Duration{0, 2250 * time.Millisecond}
	if !reflect.DeepEqual(starts, wantStarts) || other != 200 || stop.Status != "failed" || stop.Reason != verifyStopped429 || stop.HTTPStatus != 429 || blocked.Status != "skipped" || blocked.Reason != verifyStopped429 {
		t.Fatalf("starts=%v stop=%+v blocked=%+v other=%d", starts, stop, blocked, other)
	}
	if stop.URL != "" || stop.Params != nil || stop.BodyShape != "" || blocked.URL != "" {
		t.Fatal("pacing failure leaked diagnostic values")
	}
	report := p.report()
	host := report.Hosts[1]
	if report.Attempts != 3 || report.HostCount != 2 || report.Skipped != 1 || host.Host != "provider.test" || host.Attempts != 2 || host.HTTP429Responses != 2 || host.RetryAfter != "99" || host.StopReason != verifyStopped429 || host.MinStartSpacingMS == nil || *host.MinStartSpacingMS != 2250 {
		t.Fatalf("incorrect physical accounting: %+v", report)
	}
}

func TestVerificationPacerRetryAfterDateTimeoutAnd429Reset(t *testing.T) {
	base := time.Now().Truncate(time.Second)
	now := base
	var starts []time.Duration
	p := newVerificationPacer(roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		starts = append(starts, now.Sub(base))
		switch len(starts) {
		case 1:
			return pacedTestResponse(429, "", base.Add(5*time.Second).UTC().Format(http.TimeFormat)), nil
		case 2:
			return pacedTestResponse(200, "ok", "garbage-secret-url"), nil
		case 3:
			return pacedTestResponse(429, "", "0"), nil
		default:
			return pacedTestResponse(204, "", ""), nil
		}
	}), verificationClock{now: func() time.Time { return now }, wait: func(_ context.Context, d time.Duration) error {
		now = now.Add(d)
		return nil
	}})
	paced := &verificationPacedCandidate{pacer: p}
	const endpoint = "https://provider.test/"
	short, cancel := context.WithDeadline(context.Background(), base.Add(3*time.Second))
	defer cancel()
	_, first := pacedTestCall(t, paced, short, http.MethodGet, endpoint)
	_, blocked := pacedTestCall(t, paced, short, http.MethodGet, endpoint)
	if first.Status != "failed" || first.Reason != verifyHTTP429 || blocked.Status != "skipped" || blocked.Reason != verifyWaitTimeout || len(starts) != 1 || !now.Equal(base) {
		t.Fatalf("should not call or wait beyond the deadline: first=%+v blocked=%+v starts=%v now=%v", first, blocked, starts, now.Sub(base))
	}
	status, _ := pacedTestCall(t, paced, context.Background(), http.MethodGet, endpoint)
	recovered, _ := pacedTestCall(t, paced, context.Background(), http.MethodGet, endpoint)
	want := []time.Duration{0, 5 * time.Second, 6 * time.Second, 7 * time.Second}
	if !reflect.DeepEqual(starts, want) || status != 200 || recovered != 204 || p.report().Hosts[0].StopReason != "" || p.report().Hosts[0].RetryAfter != "0" {
		t.Fatalf("isolated 429 failed to recover: starts=%v ordinary=%d recovered=%d", starts, status, recovered)
	}
	for _, value := range []string{"-1", "+1", "1.5", "https://example.test/?secret=abc"} {
		if got, _ := verificationRetryAt(value, base); !got.IsZero() {
			t.Errorf("malformed Retry-After accepted: %v", got)
		}
	}
	if got, _ := verificationRetryAt("10000000000000000000000000000", base); !got.After(base.Add(100 * 365 * 24 * time.Hour)) {
		t.Errorf("overflowing Retry-After must never silently shorten: %v", got)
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

func TestVerificationQuotaEnvelopeMixedAndNegativeControls(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"response":{"header":{"resultCode":"00"}},"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":22}}}`, true},
		{`{"response":{"header":{"resultCode":"00"},"body":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":22}}}}}`, true},
		{`<response><body><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>22</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse></body></response>`, true},
		{`{"response":{"body":{"returnReasonCode":22}}}`, false},
		{`{"response":{"header":{"resultCode":"22","resultMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}}}`, true},
		{`{"response":{"header":{"returnReasonCode":"22","returnReasonCode":"00","resultCode":"00"}}}`, true},
		{`{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnAuthMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}}}`, true},
		{`<response xmlns:api="urn:synthetic"><header><resultCode>00</resultCode></header><api:cmmMsgHeader><api:returnReasonCode>22</api:returnReasonCode></api:cmmMsgHeader></response>`, true},
		{`<OpenAPI_ServiceResponse><cmmMsgHeader><returnAuthMsg>LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR</returnAuthMsg></cmmMsgHeader></OpenAPI_ServiceResponse>`, true},
		{`{"response":{"header":{"resultCode":"22","returnReasonCode":"30"},"body":{"items":[{"returnReasonCode":22}]}}}`, false},
		{`<response><body><items><item><returnReasonCode>22</returnReasonCode></item></items></body></response>`, false},
		{`{"response":{"header":{"message":"returnReasonCode: 22"}}}`, false},
		{`{"response":{"header":{"returnReasonCode":22.4}}}`, false},
		{`{"array":[!,`, false},
	} {
		if got := verificationQuotaEnvelope([]byte(tc.body)); got != tc.want {
			t.Errorf("quota=%v want=%v for %s", got, tc.want, tc.body)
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
	if code != exitRequest || stderr != "" || !reflect.DeepEqual(hosts, []string{"openapi.q-net.or.kr", "probe.test", "apis.data.go.kr"}) || report.Summary.Verified != 1 || report.Summary.Failed != 2 || report.Summary.Skipped != 2 || report.Results[0].Reason != verifyHTTP429 || report.Results[1].Reason != verifyWaitTimeout || report.Results[3].Reason != verifyWaitTimeout || report.Politeness.Attempts != 3 || report.Politeness.Skipped != 2 {
		t.Fatalf("adapter/probe pacing failed: exit=%d hosts=%v stdout=%s stderr=%s", code, hosts, stdout, stderr)
	}
	if strings.Contains(stdout, "synthetic-adapter-key") || strings.Contains(stdout, "redaction-negative-control") {
		t.Fatal("adapter/probe report leaked provider values")
	}
}
