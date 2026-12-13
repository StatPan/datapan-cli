package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const reviewedHealthStaticFixture = "testdata/health-static/reviewed-plan.json"
const reviewedHealthStaticDigest = "5d93c770e6bd4316c85104ce290eab6df0c30a38ef57632e1d6853e39d0cc439"
const mockHealthStaticKey = "mock-health-key+="
const goodHealthStaticJSON = `{"response":{"header":{"resultCode":"00","resultMsg":"NORMAL SERVICE"},"body":{"items":[{"name":"private-row"}]}}}`
const goodHealthStaticXML = `<?xml version="1.0"?><response><header><resultCode>INFO-00</resultCode><resultMsg>NORMAL SERVICE.</resultMsg></header><body/></response>`

type healthStaticTestEnv func(string) (string, bool)

func (e healthStaticTestEnv) LookupEnv(name string) (string, bool) { return e(name) }

func healthStaticArgs(path, digest string, index int) []string {
	return []string{"health", "observe", "--plan", path, "--plan-sha256", digest, "--shard-index", fmt.Sprint(index)}
}

func TestHealthStaticReviewedShards(t *testing.T) {
	paths := []string{
		"/B552657/HolidyEmgncClnicInsttInfoInqireService/getHolidyClnicPosblEgytFullDown",
		"/B552657/ErmctInsttInfoInqireService/getParmacyFullDown",
		"/B552657/AEDInfoInqireService/getAedFullDown",
		"/B552657/HsptlAsembySearchService/getHsptlMdcncFullDown",
		"/6300000/openapi2022/restrnt/getrestrnt",
		"/9760000/CommonCodeService/getCommonSgCodeList",
		"/B551182/codeInfoService/getMedicInsttClassesCodeList",
		"/B554287/resrceInfoInqireService2/getPrvateResrcByProvdServiceInfoInqire2",
	}
	for index, path := range paths {
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			calls, envReads := 0, 0
			var stdout, stderr bytes.Buffer
			client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				deadline, ok := req.Context().Deadline()
				if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 10*time.Second {
					t.Fatal("request did not carry a bounded deadline")
				}
				if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.Host != "apis.data.go.kr" ||
					req.URL.EscapedPath() != path || req.URL.User != nil || req.URL.Fragment != "" || !req.Close || req.Body != nil {
					t.Fatal("request did not use the expected fixed HTTPS target")
				}
				wantQuery := url.Values{"serviceKey": {mockHealthStaticKey}, "pageNo": {"1"}, "numOfRows": {"1"}}
				if !reflect.DeepEqual(req.URL.Query(), wantQuery) {
					t.Fatal("request did not contain exactly the fixed safe query")
				}
				body := goodHealthStaticXML
				if index == 4 {
					body = strings.Replace(goodHealthStaticJSON, `"00"`, `"C00"`, 1)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			env := healthStaticTestEnv(func(name string) (string, bool) {
				envReads++
				if name != healthStaticCredentialEnv {
					t.Fatal("unexpected environment read")
				}
				return "mock-health-key%2B%3D", true
			})
			code := Run(healthStaticArgs(reviewedHealthStaticFixture, reviewedHealthStaticDigest, index), &stdout, &stderr, env, client)
			if code != exitOK || stderr.Len() != 0 || calls != 1 || envReads != 1 {
				t.Fatalf("exit=%d calls=%d env=%d stderr=%q", code, calls, envReads, stderr.String())
			}
			var got map[string]any
			want := map[string]any{
				"schema_version": "datapan.health-static-observation.v1", "plan_sha256": reviewedHealthStaticDigest,
				"shard_index": float64(index), "membership_digest": healthStaticMembership[index],
				"request_started": true, "response_observed": true, "terminal_state": "verified",
			}
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("unexpected receipt: %s", stdout.String())
			}
		})
	}
}

func TestHealthStaticPlanTamperBeforeEnvAndDispatch(t *testing.T) {
	original, err := os.ReadFile(reviewedHealthStaticFixture)
	if err != nil {
		t.Fatal(err)
	}
	// These substitutions land in shard 7 while shard 0 is selected. Always
	// regenerate the caller digest, and also the member digest if applicable.
	mutations := map[string][2]string{
		"endpoint path":      {"getPrvateResrcByProvdServiceInfoInqire2", "getPrvateResrcByProvdServiceInfoInqire"},
		"upstream operation": {`"71297"`, `"71298"`},
		"dataset":            {`"15001839"`, `"15001840"`},
		"name":               {"민간 자원별 제공서비스 정보 조회", "different name"},
		"id":                 {`"hrop-00000008"`, `"hrop-00000009"`},
		"cli key":            {"756005c3dc48abf59c4a2dc98717004ec584db567811fa6f5f52117e40f2dedb", strings.Repeat("a", 64)},
		"host":               {`"apis.data.go.kr"`, `"example.invalid"`},
		"credential type":    {`"service_key"`, `"other"`},
		"safe parameter cap": {`"maximum": 1`, `"maximum": 2`},
		"budget":             {`"request_budget": 1`, `"request_budget": 2`},
		"timeout":            {`"timeout_ceiling_ms": 10000`, `"timeout_ceiling_ms": 20000`},
		"unknown field":      {`"operation_id": "hrop-00000008"`, `"operation_id": "hrop-00000008", "extra": true`},
		"duplicate field":    {`"operation_id": "hrop-00000008"`, `"operation_id": "hrop-00000009", "operation_id": "hrop-00000008"`},
		"case-folded field":  {`"operation_id": "hrop-00000008"`, `"Operation_id": "hrop-00000008"`},
		"wrong binding path": {`"path": "manifest.json"`, `"path": "other.json"`},
		"wrong shard index":  {`"index": 7`, `"index": 0`},
	}
	reject := func(t *testing.T, data []byte, digest string) {
		t.Helper()
		candidate := filepath.Join(t.TempDir(), "local-plan-name-must-not-leak.json")
		if err := os.WriteFile(candidate, data, 0600); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		env := healthStaticTestEnv(func(string) (string, bool) { t.Fatal("env read before plan validation"); return "", false })
		client := roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("invalid plan dispatched"); return nil, nil })
		code := Run(healthStaticArgs(candidate, digest, 0), &out, &errOut, env, client)
		if code != exitUsage || out.Len() != 0 || errOut.String() != errHealthStaticPlan.Error()+"\n" {
			t.Fatalf("unexpected rejection: %d %s %s", code, &out, &errOut)
		}
	}
	for name, pair := range mutations {
		t.Run(name, func(t *testing.T) {
			pos := bytes.LastIndex(original, []byte(pair[0]))
			if pos < 0 {
				t.Fatal("mutation did not match fixture")
			}
			changed := string(original[:pos]) + pair[1] + string(original[pos+len(pair[0]):])
			if name != "duplicate field" {
				var plan struct {
					Shards []struct{ Members []map[string]any }
				}
				if err := json.Unmarshal([]byte(changed), &plan); err != nil {
					t.Fatal(err)
				}
				members, err := json.Marshal(plan.Shards[7].Members)
				if err != nil {
					t.Fatal(err)
				}
				changed = strings.Replace(changed, healthStaticMembership[7], healthStaticSHA256(members), 1)
			}
			reject(t, []byte(changed), healthStaticSHA256([]byte(changed)))
		})
	}
	t.Run("digest mismatch", func(t *testing.T) { reject(t, original, strings.Repeat("a", 64)) })
	t.Run("oversized", func(t *testing.T) {
		big := append(append([]byte(nil), original...), bytes.Repeat([]byte{' '}, healthStaticPlanMaxBytes)...)
		reject(t, big, healthStaticSHA256(big))
	})
}

func TestHealthStaticManifestRotationRetainsMembership(t *testing.T) {
	original, err := os.ReadFile(reviewedHealthStaticFixture)
	if err != nil {
		t.Fatal(err)
	}
	rotated := bytes.Replace(original, []byte("32e9eac83dbc8c4c6c5404be5aa4934068294f9c886e84ba813624052b4c3b8a"), bytes.Repeat([]byte{'a'}, 64), 1)
	if bytes.Equal(original, rotated) {
		t.Fatal("manifest binding mutation did not apply")
	}
	candidate := filepath.Join(t.TempDir(), "rotated.json")
	if err := os.WriteFile(candidate, rotated, 0600); err != nil {
		t.Fatal(err)
	}
	digest := healthStaticSHA256(rotated)
	code, stdout, stderr := runTest(healthStaticArgs(candidate, digest, 0), fakeEnv{healthStaticCredentialEnv: mockHealthStaticKey},
		roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(goodHealthStaticJSON))}, nil
		}))
	if code != exitOK || stderr != "" || !strings.Contains(stdout, digest) {
		t.Fatalf("rotated manifest evidence: %d %s %s", code, stdout, stderr)
	}
}

func TestHealthStaticNoOverridesOrDotEnv(t *testing.T) {
	t.Setenv(healthStaticCredentialEnv, "")
	if err := os.Unsetenv(healthStaticCredentialEnv); err != nil {
		t.Fatal(err)
	}
	workdir, err := filepath.Abs(reviewedHealthStaticFixture)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".env", []byte(healthStaticCredentialEnv+"="+mockHealthStaticKey+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	base := healthStaticArgs(workdir, reviewedHealthStaticDigest, 0)
	missing := append([]string(nil), base[:6]...)
	unknown := append(append([]string(nil), base...), "--url", "https://example.invalid")
	duplicate := append(append([]string(nil), base[:6]...), "--plan", workdir)
	client := roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("invalid invocation dispatched"); return nil, nil })
	var stdout, stderr bytes.Buffer
	if code := Run(base, &stdout, &stderr, RealEnv{}, client); code != exitUsage || stdout.Len() != 0 ||
		!strings.Contains(stderr.String(), healthStaticCredentialEnv) {
		t.Fatalf(".env unexpectedly satisfied credential lookup: %d %s %s", code, &stdout, &stderr)
	}
	for _, args := range [][]string{base, missing, unknown, duplicate, healthStaticArgs(workdir, reviewedHealthStaticDigest, 8)} {
		code, stdout, stderr := runTest(args, fakeEnv{"DATA_GO_KR_SERVICE_KEY": mockHealthStaticKey}, client)
		if code != exitUsage || stdout != "" || strings.Contains(stderr, "example.invalid") || strings.Contains(stderr, mockHealthStaticKey) {
			t.Fatalf("unsafe invocation result: %d %s %s", code, stdout, stderr)
		}
	}
}

func TestHealthStaticUnverifiedResponsesFailClosed(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		err    error
	}{
		{"redirect", 302, "", nil}, {"http failure with success body", 403, goodHealthStaticJSON, nil},
		{"accepted with success body", 202, goodHealthStaticJSON, nil},
		{"partial with success body", 206, goodHealthStaticXML, nil},
		{"empty", 200, "", nil}, {"html", 200, "<html>private-row</html>", nil},
		{"http-only", 200, `{"response":{"header":{},"body":{}}}`, nil},
		{"conflicting JSON envelope", 200, strings.Replace(goodHealthStaticJSON, `{"response"`, `{"error":"provider failure","response"`, 1), nil},
		{"response-level result code", 200, strings.Replace(goodHealthStaticJSON, `"response":{`, `"response":{"resultCode":"03",`, 1), nil},
		{"response-level error", 200, strings.Replace(goodHealthStaticJSON, `"response":{`, `"response":{"error":"private-row",`, 1), nil},
		{"header-level return reason", 200, strings.Replace(goodHealthStaticJSON, `"header":{`, `"header":{"returnReasonCode":30,`, 1), nil},
		{"header-level error", 200, strings.Replace(goodHealthStaticJSON, `"header":{`, `"header":{"error":"private-row",`, 1), nil},
		{"XML response-level reason", 200, strings.Replace(goodHealthStaticXML, `<response>`, `<response><returnReasonCode>30</returnReasonCode>`, 1), nil},
		{"XML header-level reason", 200, strings.Replace(goodHealthStaticXML, `<header>`, `<header><returnReasonCode>30</returnReasonCode>`, 1), nil},
		{"XML header-level error", 200, strings.Replace(goodHealthStaticXML, `<header>`, `<header><error>private-row</error>`, 1), nil},
		{"XML header error attribute", 200, strings.Replace(goodHealthStaticXML, `<header>`, `<header returnReasonCode="30">`, 1), nil},
		{"JSON direct body error", 200, strings.Replace(goodHealthStaticJSON, `"body":{`, `"body":{"error":"SERVICE_KEY_IS_NOT_REGISTERED_ERROR",`, 1), nil},
		{"JSON nested body error envelope", 200, strings.Replace(goodHealthStaticJSON, `"body":{`, `"body":{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":30}},`, 1), nil},
		{"JSON nested items error envelope", 200, strings.Replace(goodHealthStaticJSON, `[{"name":"private-row"}]`, `{"OpenAPI_ServiceResponse":{"cmmMsgHeader":{"returnReasonCode":30}}}`, 1), nil},
		{"JSON scalar pagination error", 200, strings.Replace(goodHealthStaticJSON, `"body":{`, `"body":{"totalCount":{"error":"provider failure"},`, 1), nil},
		{"XML direct body error", 200, strings.Replace(goodHealthStaticXML, `<body/>`, `<body><error>SERVICE_KEY_IS_NOT_REGISTERED_ERROR</error></body>`, 1), nil},
		{"XML nested body error envelope", 200, strings.Replace(goodHealthStaticXML, `<body/>`, `<body><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>30</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse></body>`, 1), nil},
		{"XML nested items error envelope", 200, strings.Replace(goodHealthStaticXML, `<body/>`, `<body><items><OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>30</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse></items></body>`, 1), nil},
		{"XML invalid pagination envelope", 200, strings.Replace(goodHealthStaticXML, `<body/>`, `<body><totalCount><error>provider failure</error></totalCount></body>`, 1), nil},
		{"C00 XML restaurant", 200, strings.Replace(goodHealthStaticXML, `INFO-00`, `C00`, 1), nil},
		{"row code", 200, `{"response":{"header":{},"body":{"row":{"resultCode":"00","resultMsg":"NORMAL SERVICE"}}}}`, nil},
		{"xml row code", 200, `<response><header/><body><resultCode>00</resultCode><resultMsg>NORMAL SERVICE</resultMsg></body></response>`, nil},
		{"malformed xml", 200, goodHealthStaticXML + "<", nil},
		{"duplicate code", 200, strings.Replace(goodHealthStaticJSON, `"resultCode":"00"`, `"resultCode":"03","resultCode":"00"`, 1), nil},
		{"error message", 200, strings.Replace(goodHealthStaticJSON, "NORMAL SERVICE", "INVALID private-row", 1), nil},
		{"unknown provider code", 200, strings.Replace(goodHealthStaticJSON, `"00"`, `"03"`, 1), nil},
		{"C00 wrong target", 200, strings.Replace(goodHealthStaticJSON, `"00"`, `"C00"`, 1), nil},
		{"null body", 200, `{"response":{"header":{"resultCode":"00","resultMsg":"NORMAL SERVICE"},"body":null}}`, nil},
		{"oversized", 200, goodHealthStaticJSON + strings.Repeat(" ", int(healthTransportMaxBytes)), nil},
		{"transport error", 0, "", errors.New("https://private.example/?serviceKey=" + mockHealthStaticKey)},
		{"timeout", 0, "", context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			client := roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				if test.err != nil {
					return nil, test.err
				}
				return &http.Response{
					StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.body)),
					Header: http.Header{"Location": {"https://private.example/"}},
				}, nil
			})
			shard := 0
			if test.name == "C00 XML restaurant" {
				shard = 4
			}
			code, stdout, stderr := runTest(healthStaticArgs(reviewedHealthStaticFixture, reviewedHealthStaticDigest, shard),
				fakeEnv{healthStaticCredentialEnv: mockHealthStaticKey}, client)
			if code != exitRequest || calls != 1 || stdout != "" || stderr != "health observation did not verify provider success\n" {
				t.Fatalf("not fail-closed: %d %d %s %s", code, calls, stdout, stderr)
			}
		})
	}
}

func TestHealthStaticProviderStatusDoesNotInspectRows(t *testing.T) {
	jsonBody := strings.Replace(goodHealthStaticJSON, `{"name":"private-row"}`, `{"error":"row field","resultCode":"03","returnReasonCode":30}`, 1)
	jsonBody = strings.Replace(jsonBody, `"00"`, `"info-00"`, 1)
	jsonBody = strings.Replace(jsonBody, `"body":{`, `"body":{"pageNo":1,"numOfRows":"1","totalCount":3,`, 1)
	wrappedJSONBody := strings.Replace(jsonBody, `[{"error":"row field","resultCode":"03","returnReasonCode":30}]`, `{"item":{"error":"row field","resultCode":"03","returnReasonCode":30}}`, 1)
	xmlBody := strings.Replace(goodHealthStaticXML, `<body/>`, `<body><items><item error="row attribute"><resultCode>03</resultCode><returnReasonCode>30</returnReasonCode><error>row field</error></item></items><pageNo>1</pageNo><numOfRows>1</numOfRows><totalCount>3</totalCount></body>`, 1)
	xmlBody = strings.Replace(xmlBody, "INFO-00", "info-00", 1)
	for name, body := range map[string]string{"JSON": jsonBody, "JSON wrapper": wrappedJSONBody, "XML": xmlBody} {
		t.Run(name, func(t *testing.T) {
			if !healthStaticProviderVerified(healthHTTPResponse{StatusCode: http.StatusOK, Body: []byte(body)}, 5) {
				t.Fatal("accepted lowercase provider code was overridden by unrelated row fields")
			}
		})
	}
}
