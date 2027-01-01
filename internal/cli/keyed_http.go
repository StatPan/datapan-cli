package cli

import (
	"errors"
	"net/http"

	"github.com/StatPan/datapan-cli/internal/datago"
)

var errKeyHTTPS = errors.New("키 전송은 공식 HTTPS 주소에서만 가능합니다. 제공기관 안내에서 HTTPS 주소를 확인하거나 원천 사이트를 이용하세요.")

func httpsEndpoint(raw string) bool { return datago.HTTPSAddress(raw) }

// Keep public downloads on their own redirect policy. Provider adapters can
// construct a new URL, so recheck the actual request at dispatch as well.
type keyedClient struct{ client HTTPClient }

func (c keyedClient) Do(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil || !httpsEndpoint(req.URL.String()) {
		return nil, errKeyHTTPS
	}
	// Preserve the original status for Health receipts and verification pacing.
	return healthSingleRequestClient(c.client).Do(req)
}
