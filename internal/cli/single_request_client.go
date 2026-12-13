package cli

import "net/http"

// Configure a private client/transport, leaving the supplied client's routing
// (including proxies and dial policy) unchanged. A fresh HTTP/1 connection
// per request removes net/http's reused-connection and HTTP/2 stream replays.
// A custom injected RoundTripper is responsible for its own wire behavior.
func configureSingleRequestClient(client *http.Client) {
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
