package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/StatPan/datapan-cli/internal/datago"
	"golang.org/x/net/idna"
)

const (
	verifyStartSpacing = time.Second
	verifySustained429 = 2
	verifyHTTP429      = "http_429"
	verifyStopped429   = "sustained_http_429"
	verifyStoppedQuota = "data_go_kr_quota_exhausted"
	verifyWaitTimeout  = "politeness_wait_timeout"
)

type verificationClock struct {
	now  func() time.Time
	wait func(context.Context, time.Duration) error
}

func liveVerificationClock() verificationClock {
	return verificationClock{time.Now, func(ctx context.Context, delay time.Duration) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
}

// verificationPacer belongs to one general verify invocation. Each target
// hostname shares a gate, irrespective of adapter, scheme, or port. State is
// constant per host; no response details or attempt histories are retained.
type verificationPacer struct {
	client HTTPClient
	clock  verificationClock
	mu     sync.Mutex
	hosts  map[string]*verificationHost
}

type verificationHost struct {
	gate        chan struct{}
	lastStart   time.Time
	nextStart   time.Time
	consecutive int
	report      datago.VerificationPolitenessHost
}

type verificationLimitOutcome struct {
	host   string
	reason string
	status int // Zero when no throttled response was received for this result.
}

func newVerificationPacer(client HTTPClient, clock verificationClock) *verificationPacer {
	return &verificationPacer{client: healthSingleRequestClient(client), clock: clock,
		hosts: make(map[string]*verificationHost)}
}

func verifyHostKey(hostname string) string {
	if addr, err := netip.ParseAddr(hostname); err == nil {
		return addr.WithZone("").Unmap().String()
	}
	host, err := idna.Lookup.ToASCII(hostname)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func (p *verificationPacer) host(key string) *verificationHost {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.hosts[key]
	if h == nil {
		h = &verificationHost{gate: make(chan struct{}, 1), report: datago.VerificationPolitenessHost{Host: key}}
		p.hosts[key] = h
	}
	return h
}

// verificationPacedCandidate binds transport observations to one report row.
// It checks the actual HTTP target, not an adapter's advertised endpoint.
type verificationPacedCandidate struct {
	pacer *verificationPacer
	mu    sync.Mutex
	mark  verificationLimitOutcome
}

func (c *verificationPacedCandidate) Do(req *http.Request) (*http.Response, error) {
	key := verifyHostKey(req.URL.Hostname())
	if key == "" {
		return nil, errors.New("verification request has no hostname")
	}
	resp, outcome, err := c.pacer.do(req, c.pacer.host(key))
	if outcome.reason != "" {
		outcome.host = key
		c.mu.Lock()
		// If an adapter attempts another request after receiving a throttle,
		// preserve the observed failure rather than upgrading it to a skip.
		if c.mark.status == 0 {
			c.mark = outcome
		}
		c.mu.Unlock()
		return nil, errors.New(outcome.reason)
	}
	return resp, err
}

func (p *verificationPacer) do(req *http.Request, host *verificationHost) (*http.Response, verificationLimitOutcome, error) {
	sent := false
	defer func() {
		if !sent && req.Body != nil {
			_ = req.Body.Close()
		}
	}()
	ctx := req.Context()
	select {
	case host.gate <- struct{}{}:
		defer func() { <-host.gate }()
	case <-ctx.Done():
		return nil, verificationLimitOutcome{}, ctx.Err()
	}
	if host.report.StopReason != "" {
		return nil, verificationLimitOutcome{reason: host.report.StopReason}, nil
	}

	var first429 bool
	for {
		if err := p.waitToStart(ctx, host.nextStart); err != nil {
			if first429 {
				return nil, verificationLimitOutcome{reason: verifyHTTP429, status: http.StatusTooManyRequests}, nil
			}
			if !host.nextStart.IsZero() && p.clock.now().Before(host.nextStart) {
				return nil, verificationLimitOutcome{reason: verifyWaitTimeout}, err
			}
			return nil, verificationLimitOutcome{}, err
		}
		start := p.clock.now()
		if host.report.Attempts > 0 {
			spacing := start.Sub(host.lastStart).Milliseconds()
			if host.report.MinStartSpacingMS == nil || spacing < *host.report.MinStartSpacingMS {
				host.report.MinStartSpacingMS = &spacing
			}
		}
		host.lastStart = start
		host.report.Attempts++
		sent = true
		resp, err := p.client.Do(req)
		observedAt := p.clock.now()
		// Waiting from response/error observation also covers a slow dial:
		// dispatch timestamps alone cannot guarantee spacing on the wire.
		host.nextStart = observedAt.Add(verifyStartSpacing)
		if err != nil || resp == nil {
			closeVerificationResponse(resp)
			host.consecutive = 0
			if first429 {
				return nil, verificationLimitOutcome{reason: verifyHTTP429, status: http.StatusTooManyRequests}, nil
			}
			if err == nil {
				err = errors.New("verification request returned no response")
			}
			return nil, verificationLimitOutcome{}, err
		}
		retryAt, retryAfter := verificationRetryAt(resp.Header.Get("Retry-After"), observedAt)
		if retryAfter != "" {
			host.report.RetryAfter = retryAfter
		}
		if retryAt.After(host.nextStart) {
			host.nextStart = retryAt
		}
		status := resp.StatusCode
		var quota bool
		if host.report.Host == "data.go.kr" || strings.HasSuffix(host.report.Host, ".data.go.kr") {
			quota, err = inspectVerificationQuota(resp)
			if inspectedAt := p.clock.now().Add(verifyStartSpacing); inspectedAt.After(host.nextStart) {
				host.nextStart = inspectedAt
			}
		}
		if status == http.StatusTooManyRequests {
			host.report.HTTP429Responses++
			host.consecutive++
		} else {
			host.consecutive = 0
		}
		if quota {
			host.report.StopReason = verifyStoppedQuota
		} else if host.consecutive >= verifySustained429 {
			host.report.StopReason = verifyStopped429
		}
		if host.report.StopReason != "" {
			closeVerificationResponse(resp)
			return nil, verificationLimitOutcome{reason: host.report.StopReason, status: status}, nil
		}
		if status == http.StatusTooManyRequests {
			closeVerificationResponse(resp)
			// Retry at most once, and only when there is no body to replay.
			if err == nil && !first429 && (req.Method == http.MethodGet || req.Method == http.MethodHead) && (req.Body == nil || req.Body == http.NoBody) {
				first429 = true
				continue
			}
			return nil, verificationLimitOutcome{reason: verifyHTTP429, status: status}, nil
		}
		if err != nil {
			closeVerificationResponse(resp)
			return nil, verificationLimitOutcome{}, err
		}
		return resp, verificationLimitOutcome{}, nil
	}
}

func closeVerificationResponse(resp *http.Response) {
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
}

func (p *verificationPacer) waitToStart(ctx context.Context, next time.Time) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := p.clock.now()
		if deadline, ok := ctx.Deadline(); ok && (!now.Before(deadline) || !next.Before(deadline)) {
			return context.DeadlineExceeded
		}
		if wait := next.Sub(now); wait > 0 {
			if err := p.clock.wait(ctx, wait); err != nil {
				return err
			}
			continue // Never start early, even if the wait returned early.
		}
		return nil
	}
}

func verificationRetryAt(value string, now time.Time) (time.Time, string) {
	value = strings.TrimSpace(value)
	if value != "" && strings.Trim(value, "0123456789") == "" {
		seconds, err := strconv.ParseUint(value, 10, 64)
		if err != nil || seconds > uint64(math.MaxInt64/int64(time.Second)) {
			// Keep the delay effective without copying unbounded digits to the report.
			return now.Add(time.Duration(math.MaxInt64)), ""
		}
		return now.Add(time.Duration(seconds) * time.Second), strconv.FormatUint(seconds, 10)
	}
	date, err := http.ParseTime(value)
	if err != nil {
		return time.Time{}, ""
	}
	return date, date.UTC().Format(http.TimeFormat)
}

// finishCandidate replaces only pacing-affected rows, before the next candidate.
func (c *verificationPacedCandidate) finishCandidate(results []datago.VerificationResult) {
	if c == nil {
		return
	}
	c.mu.Lock()
	mark := c.mark
	c.mark = verificationLimitOutcome{}
	c.mu.Unlock()
	if mark.reason == "" {
		return
	}
	result := &results[len(results)-1]
	result.EndpointHost = mark.host
	result.Status = "failed"
	if mark.status == 0 {
		result.Status = "skipped"
		c.pacer.hosts[mark.host].report.Skipped++
	}
	result.Reason, result.HTTPStatus = mark.reason, mark.status
	result.SemanticStatus, result.ProviderStatus = "", nil
	result.URL, result.Params, result.BodyShape = "", nil, ""
}

func (p *verificationPacer) report() *datago.VerificationPoliteness {
	if p == nil {
		return nil
	}
	report := &datago.VerificationPoliteness{Hosts: make([]datago.VerificationPolitenessHost, 0, len(p.hosts))}
	for _, host := range p.hosts {
		if host.report.Attempts == 0 && host.report.Skipped == 0 {
			continue
		}
		report.Hosts = append(report.Hosts, host.report)
		report.Attempts += host.report.Attempts
		report.Skipped += host.report.Skipped
	}
	slices.SortFunc(report.Hosts, func(a, b datago.VerificationPolitenessHost) int { return strings.Compare(a.Host, b.Host) })
	report.HostCount = len(report.Hosts)
	return report
}

func printVerificationPoliteness(out io.Writer, report *datago.VerificationPoliteness) {
	if report == nil {
		return
	}
	fmt.Fprintf(out, "  physical attempts: %d across %d hosts; politeness skips: %d\n", report.Attempts, report.HostCount, report.Skipped)
	for _, host := range report.Hosts {
		spacing := "not measured"
		if host.MinStartSpacingMS != nil {
			spacing = fmt.Sprintf("%dms", *host.MinStartSpacingMS)
		}
		fmt.Fprintf(out, "    %s: attempts=%d http_429=%d min_start_spacing=%s skipped=%d", host.Host, host.Attempts, host.HTTP429Responses, spacing, host.Skipped)
		if host.RetryAfter != "" {
			fmt.Fprintf(out, " retry_after=%q", host.RetryAfter)
		}
		if host.StopReason != "" {
			fmt.Fprintf(out, " stop=%s", host.StopReason)
		}
		fmt.Fprintln(out)
	}
}
