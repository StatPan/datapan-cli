package datago

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Configure a private client/transport, leaving the supplied client's routing
// (including proxies and dial policy) unchanged. A fresh HTTP/1 connection
// per request removes net/http's reused-connection and HTTP/2 stream replays.
// A custom injected RoundTripper is responsible for its own wire behavior.
func ConfigureSingleRequestClient(client *http.Client) {
	if _, configured := client.Transport.(singleRequestTransport); configured {
		return
	}
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	if standard, ok := transport.(*http.Transport); ok {
		copy := standard.Clone()
		copy.DisableKeepAlives = true
		copy.Protocols = new(http.Protocols)
		copy.Protocols.SetHTTP1(true)
		copy.ForceAttemptHTTP2 = false
		copy.TLSNextProto = nil
		if copy.TLSClientConfig != nil {
			copy.TLSClientConfig.NextProtos = []string{"http/1.1"}
		}
		transport = copy
	}
	client.Transport = singleRequestTransport{transport}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
}

type singleRequestTransport struct{ http.RoundTripper }

func (t singleRequestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(req)
	if resp != nil && resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.Header.Get("Location") != "" {
		// net/http parses Location before CheckRedirect, so an invalid value
		// can otherwise leak a provider-supplied URL in an error string.
		copy := *resp
		copy.Header = resp.Header.Clone()
		copy.Header.Del("Location")
		resp = &copy
	}
	return resp, err
}

// RetryAt returns the retry deadline and canonical, safe-to-report evidence.
func RetryAt(value string, now time.Time) (time.Time, string) {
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
