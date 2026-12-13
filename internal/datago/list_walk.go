package datago

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

// The list endpoint has one fixed host. Never reset its dispatch gate between
// pages, and never follow a redirect to another host (or another list URL).
type listWalk struct {
	client HTTPClient
	next   time.Time
}

func newListWalk(client HTTPClient) *listWalk {
	if c, ok := client.(*http.Client); ok {
		if c == nil {
			c = http.DefaultClient
		}
		copy := *c
		ConfigureSingleRequestClient(&copy)
		client = &copy
	}
	return &listWalk{client: client}
}

func (w *listWalk) wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if deadline, ok := ctx.Deadline(); ok && !w.next.Before(deadline) {
			return context.DeadlineExceeded
		}
		delay := time.Until(w.next)
		if delay <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func (w *listWalk) page(ctx context.Context, opts ImportOptions, page int) (OpenDataListResponse, int, error) {
	for attempt := 0; ; attempt++ {
		req, err := openDataListRequest(ctx, opts, page)
		if err != nil {
			return OpenDataListResponse{}, 0, errors.New("invalid list request")
		}
		if err := w.wait(ctx); err != nil {
			return OpenDataListResponse{}, max(0, attempt-1), err
		}
		resp, err := w.client.Do(req)
		// DNS and TLS can delay a physical start after Do begins. Even on
		// transport failure, its return is a conservative upper bound.
		w.next = time.Now().Add(time.Second)
		var payload OpenDataListResponse
		// Honor an observed throttle even if an injected transport also reports an error.
		if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
			_, _, err = w.read(resp)
			return OpenDataListResponse{}, attempt, err
		}
		if err != nil || resp == nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			// Transport errors can contain the complete URL and both key aliases.
			err = errors.New("list request failed")
		} else {
			var terminal bool
			payload, terminal, err = w.read(resp)
			if terminal || err == nil {
				return payload, attempt, err
			}
		}
		if ctx.Err() != nil {
			return OpenDataListResponse{}, attempt, ctx.Err()
		}
		if attempt >= opts.Retries {
			return OpenDataListResponse{}, attempt, err
		}
		delay := time.Duration(math.MaxInt64)
		if opts.RetryDelay <= delay/time.Duration(attempt+1) {
			delay = opts.RetryDelay * time.Duration(attempt+1)
		}
		w.deferUntil(time.Now().Add(delay))
	}
}

func (w *listWalk) deferUntil(t time.Time) {
	if t.After(w.next) {
		w.next = t
	}
}

const maxListPageBytes = 32 << 20

func (w *listWalk) read(resp *http.Response) (OpenDataListResponse, bool, error) {
	var empty OpenDataListResponse
	if resp.Body != nil {
		defer resp.Body.Close()
	}
	retryAt, safe := RetryAt(resp.Header.Get("Retry-After"), time.Now())
	w.deferUntil(retryAt)
	if safe != "" {
		safe = "; Retry-After: " + safe
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return empty, true, fmt.Errorf("HTTP 429: quota exhausted%s", safe)
	}
	if resp.Body == nil {
		return empty, false, errors.New("missing list response")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxListPageBytes+1))
	evidence := readGatewayEnvelope(data, true)
	if evidence.quota || plainListThrottle(data) {
		return empty, true, fmt.Errorf("provider quota exhausted (HTTP %d)%s", resp.StatusCode, safe)
	}
	if len(data) > maxListPageBytes {
		return empty, true, errors.New("list response exceeds size limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return empty, resp.StatusCode >= 300 && resp.StatusCode < 400, fmt.Errorf("HTTP %d%s", resp.StatusCode, safe)
	}
	if err != nil {
		return empty, false, errors.New("list response read failed")
	}
	var page OpenDataListResponse
	if evidence.signal() != GatewayNone || (evidence.count > 0 && !gatewayOrdinarySuccess(evidence.code)) {
		return empty, false, errors.New("gateway rejected list request")
	}
	page.TotalCount = -1
	if json.Unmarshal(data, &page) != nil || page.Data == nil || page.TotalCount < 0 {
		return empty, false, errors.New("invalid list response")
	}
	return page, false, nil
}

// ODcloud uses code/msg as well as the standard gateway envelope. Keep these
// aliases local to list acquisition, never interpreting catalogue row fields.
func (e *verificationGatewayEvidence) field(name string) string {
	if e.list {
		switch name {
		case "code", "statusCode", "errorCode":
			return "resultCode"
		case "message", "msg", "errorMessage":
			return "resultMsg"
		case "error":
			return "errMsg"
		case "Error":
			return "header"
		}
	}
	return name
}

func plainListThrottle(data []byte) bool {
	body := bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(data), []byte("\xef\xbb\xbf")))
	if len(body) == 0 || body[0] == '{' || body[0] == '[' || body[0] == '<' {
		return false
	}
	words := gatewayStatusWords(string(body))
	return gatewayQuotaMessage(words) || listThrottleWords(words)
}

func listThrottleWords(words string) bool {
	if strings.Contains(words, "초과") && (strings.Contains(words, "호출") || strings.Contains(words, "요청") || strings.Contains(words, "트래픽") || strings.Contains(words, "할당량")) {
		return true
	}
	for _, token := range []string{
		"RATE LIMIT", "QUOTA EXCEED", "QUOTA EXHAUST", "THROTTL",
		"LIMITED NUMBER OF SERVICE REQUESTS", "REQUEST LIMIT EXCEEDED",
		"EXCEEDED THE ALLOWED NUMBER OF REQUESTS", "DAILY LIMIT EXCEEDED",
	} {
		if strings.Contains(words, token) {
			return true
		}
	}
	return false
}
