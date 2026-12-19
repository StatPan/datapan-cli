package datago

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func listResponse(status int, body, retry string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": {retry}}, Body: io.NopCloser(strings.NewReader(body))}
}

const listFirst = `{"data":[{"list_id":"1","resultCode":22,"list_title":"Quota exceeded"}],"totalCount":2}`

func TestListWalkPacing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		delay  time.Duration
		header string
		starts []time.Duration
	}{
		{"floor", time.Millisecond, "", []time.Duration{0, time.Second, 2 * time.Second, 3 * time.Second}},
		{"linear delay", 2 * time.Second, "", []time.Duration{0, 2 * time.Second, 6 * time.Second, 7 * time.Second}},
		{"server delay", time.Millisecond, "5", []time.Duration{0, 5 * time.Second, 6 * time.Second, 7 * time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var starts []time.Duration
				var pages []string
				client := importerRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					starts = append(starts, time.Since(start))
					pages = append(pages, req.URL.Query().Get("page"))
					switch len(starts) {
					case 1:
						return listResponse(503, "private", tc.header), nil
					case 2:
						return nil, errors.New(req.URL.String())
					case 3:
						return listResponse(200, listFirst, ""), nil
					default:
						return listResponse(200, `{"data":[{"list_id":"2"}],"totalCount":2}`, ""), nil
					}
				})
				rows, r, err := FetchDataGoKrOpenDataList(t.Context(), client, ImportOptions{All: true, Retries: 3, RetryDelay: tc.delay, ServiceKey: "private"})
				if err != nil || len(rows) != 2 || r.Retries != 2 || !reflect.DeepEqual(starts, tc.starts) || !reflect.DeepEqual(pages, []string{"1", "1", "1", "2"}) {
					t.Fatalf("starts=%v pages=%v result=%+v err=%v", starts, pages, r, err)
				}
			})
		})
	}
}

func TestListWalkQuota(t *testing.T) {
	bodies := []string{
		`<response><error><message>Rate limit exceeded</message></error></response>`,
		`<response><error>Too many requests</error></response>`,
		`{"response":{"error":{"message":"quota exceeded"}}}`,
		`<error><code>429</code></error>`,
		`<error>Too many requests</error>`,
		`{"msg":"일일 트래픽 한도를 초과하였습니다"}`,
		`{"code":429,"msg":"private"}`,
		`{"message":"RATE_LIMIT_EXCEEDED"}`,
		`{"error":{"message":"TOO MANY REQUESTS"}}`,
		`{"response":{"header":{"resultMsg":"LIMITED_NUMBER_OF_SERVICE_REQUESTS_EXCEEDS_ERROR"}}}`,
		`<returnAuthMsg>quota exceeded</returnAuthMsg>`,
		"Too many requests",
		`{"data":[],"resultCode":"00","resultCode":2.3e1}`,
	}
	for _, code := range []int{22, 23, 429} {
		bodies = append(bodies, fmt.Sprintf(`<response><error><code>%d</code></error></response>`, code), fmt.Sprintf(`{"response":{"error":{"code":%d}}}`, code))
		bodies = append(bodies, fmt.Sprintf(`{"response":{"header":{"resultCode":%d}}}`, code), fmt.Sprintf(`<OpenAPI_ServiceResponse><cmmMsgHeader><returnReasonCode>%d</returnReasonCode></cmmMsgHeader></OpenAPI_ServiceResponse>`, code))
	}
	synctest.Test(t, func(t *testing.T) {
		for _, body := range bodies {
			for _, status := range []int{200, 503} {
				calls := 0
				client := importerRoundTripFunc(func(*http.Request) (*http.Response, error) {
					calls++
					return listResponse(status, body, "private"), nil
				})
				rows, r, err := FetchDataGoKrOpenDataList(t.Context(), client, ImportOptions{ServiceKey: "private", All: true, Retries: 3})
				if calls != 1 || rows != nil || r.FailedPage != 1 || r.Retries != 0 || err == nil || !strings.Contains(err.Error(), "quota") || strings.Contains(err.Error(), "private") {
					t.Errorf("%d %s: calls=%d result=%+v err=%v", status, body, calls, r, err)
				}
			}
		}
	})
}

func TestListWalkCancel(t *testing.T) {
	for _, status := range []int{200, 503} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			client := importerRoundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				time.AfterFunc(100*time.Millisecond, cancel)
				return listResponse(status, listFirst, ""), nil
			})
			rows, r, err := FetchDataGoKrOpenDataList(ctx, client, ImportOptions{ServiceKey: "private", All: true, Retries: 3})
			if !errors.Is(err, context.Canceled) || rows != nil || calls != 1 || r.Retries != 0 {
				t.Fatalf("calls=%d result=%+v err=%v", calls, r, err)
			}
		})
	}
}

func TestListWalkRedactsFailures(t *testing.T) {
	for _, status := range []int{0, 200, 503} {
		client := importerRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if status == 0 {
				return nil, errors.New(req.URL.String())
			}
			return listResponse(status, "private", "private"), nil
		})
		rows, _, err := FetchDataGoKrOpenDataList(t.Context(), client, ImportOptions{ServiceKey: "private"})
		if err == nil || rows != nil || strings.Contains(err.Error(), "private") {
			t.Errorf("status=%d err=%v", status, err)
		}
	}
}

type listTransport func(*http.Request) (*http.Response, error)

func (f listTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestListWalkSingleRequest(t *testing.T) {
	original := &http.Transport{ForceAttemptHTTP2: true}
	walk := newListWalk(&http.Client{Transport: original})
	tr := walk.client.(*http.Client).Transport.(singleRequestTransport).RoundTripper.(*http.Transport)
	if tr == original || !tr.DisableKeepAlives || tr.ForceAttemptHTTP2 || tr.Protocols.HTTP2() || !tr.Protocols.HTTP1() || original.DisableKeepAlives {
		t.Fatal("expected isolated HTTP/1 transport without replays")
	}
	calls := 0
	client := &http.Client{Transport: listTransport(func(*http.Request) (*http.Response, error) {
		calls++
		resp := listResponse(302, "private", "")
		resp.Header.Set("Location", "https://example.invalid/private")
		return resp, nil
	})}
	_, _, err := FetchDataGoKrOpenDataList(t.Context(), client, ImportOptions{ServiceKey: "private", All: true, Retries: 3})
	if calls != 1 || err == nil || strings.Contains(err.Error(), "private") || client.CheckRedirect != nil {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestListWalkHTTP429BeforeBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const date = "Wed, 21 Oct 2015 07:28:00 GMT"
		calls := 0
		client := importerRoundTripFunc(func(*http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return listResponse(503, "private", ""), nil
			}
			resp := listResponse(429, "", date)
			resp.Body = nil // The status alone must stop retries, before attempting a read.
			return resp, nil
		})
		rows, r, err := FetchDataGoKrOpenDataList(t.Context(), client, ImportOptions{All: true, ServiceKey: "private", Retries: 3})
		if calls != 2 || rows != nil || r.Retries != 1 || err == nil || !strings.Contains(err.Error(), "HTTP 429") || !strings.Contains(err.Error(), date) {
			t.Fatalf("calls=%d result=%+v err=%v", calls, r, err)
		}
	})
}

func TestListWalkDelayedPhysicalStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var starts []time.Time
		client := importerRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			// Variable connection setup precedes the provider-visible request.
			if len(starts)%2 == 0 {
				time.Sleep(900 * time.Millisecond)
			}
			starts = append(starts, time.Now())
			switch len(starts) {
			case 1:
				return nil, errors.New("transport failure")
			case 2:
				return listResponse(503, "temporary", ""), nil
			case 3:
				return listResponse(200, listFirst, ""), nil
			default:
				return listResponse(200, `{"data":[{"list_id":"2"}],"totalCount":2}`, ""), nil
			}
		})
		_, r, err := FetchDataGoKrOpenDataList(t.Context(), client, ImportOptions{All: true, ServiceKey: "private", Retries: 3, RetryDelay: time.Millisecond})
		if err != nil || len(starts) != 4 || r.Retries != 2 {
			t.Fatalf("starts=%v result=%+v err=%v", starts, r, err)
		}
		for i := 1; i < len(starts); i++ {
			if starts[i].Sub(starts[i-1]) < time.Second {
				t.Fatalf("physical starts too close: %v", starts)
			}
		}
	})
}

func TestListWalkCountConsistency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, body := range []string{`{"data":[],"totalCount":2}`, `{"data":[],"totalCount":1}`, `{"data":[{},{}],"totalCount":2}`, `{"data":[{}],"totalCount":2,"currentCount":0}`, `{"data":[{}],"totalCount":2,"page":1}`} {
			calls := 0
			client := importerRoundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return listResponse(200, listFirst, ""), nil
				}
				return listResponse(200, body, ""), nil
			})
			rows, r, err := FetchDataGoKrOpenDataList(t.Context(), client, ImportOptions{All: true, ServiceKey: "private", Retries: 3})
			if err == nil || rows != nil || calls != 2 || r.RowsFetched != 1 || r.PagesFetched != 1 || r.FailedPage != 2 || r.TotalCount != 2 || r.Retries != 0 {
				t.Errorf("%s: calls=%d result=%+v err=%v", body, calls, r, err)
			}
		}
	})
}

func TestListWalkBoundedAndFiltered(t *testing.T) {
	for _, tc := range []struct {
		opts ImportOptions
		body string
		want int
	}{
		{ImportOptions{Pages: 1}, listFirst, 1},
		{ImportOptions{All: true, Page: 3}, `{"data":[],"totalCount":2}`, 0},
		{ImportOptions{All: true}, `{"data":[],"totalCount":0}`, 0},
		{ImportOptions{All: true, Org: "test"}, `{"data":[{}],"matchCount":1,"totalCount":20}`, 1},
	} {
		tc.opts.ServiceKey = "private"
		client := importerRoundTripFunc(func(*http.Request) (*http.Response, error) { return listResponse(200, tc.body, ""), nil })
		rows, r, err := FetchDataGoKrOpenDataList(t.Context(), client, tc.opts)
		if err != nil || len(rows) != tc.want || r.PagesFetched != 1 {
			t.Fatalf("%s: result=%+v err=%v", tc.body, r, err)
		}
	}
}
