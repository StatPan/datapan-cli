package datago

import (
	"net/url"
	"testing"
)

func TestRotationQueryOverlayPolicy(t *testing.T) {
	for _, tc := range []struct {
		name     string
		change   func(*VerificationCandidate, *url.URL, map[string]string)
		accepted bool
	}{
		{"declared-query", func(*VerificationCandidate, *url.URL, map[string]string) {}, true},
		{"location-implicit", func(c *VerificationCandidate, _ *url.URL, _ map[string]string) {
			c.Operation.RequestParams[0].location = locationAbsent
		}, true},
		{"path", func(c *VerificationCandidate, _ *url.URL, _ map[string]string) {
			c.Operation.RequestParams[0].location = locationPath
		}, false},
		{"auth-flag", func(c *VerificationCandidate, _ *url.URL, _ map[string]string) {
			c.Operation.RequestParams[0].auth = flagTrue
		}, false},
		{"canonical-default", func(c *VerificationCandidate, _ *url.URL, _ map[string]string) {
			c.Operation.DefaultParams = map[string]string{"q": "fixed"}
		}, false},
		{"smoke", func(c *VerificationCandidate, _ *url.URL, _ map[string]string) {
			c.Spec.Smoke = &Smoke{Params: map[string]string{"q": "derived"}}
		}, false},
		{"endpoint-query", func(_ *VerificationCandidate, u *url.URL, _ map[string]string) { u.RawQuery = "Q=fixed" }, false},
		{"ambiguous-declaration", func(c *VerificationCandidate, _ *url.URL, _ map[string]string) {
			c.Operation.RequestParams = append(c.Operation.RequestParams, Param{Name: "Q"})
		}, false},
		{"override-legacy-paging", func(c *VerificationCandidate, _ *url.URL, values map[string]string) {
			c.Operation.RequestParams = append(c.Operation.RequestParams, Param{Name: "numOfRows"})
			c.Params["numOfRows"], values["numOfRows"] = "1", "99999"
		}, false},
		{"authority-alias", func(c *VerificationCandidate, _ *url.URL, values map[string]string) {
			c.Operation.RequestParams = append(c.Operation.RequestParams, Param{Name: "API_key"})
			values["API_key"] = "not-a-credential"
		}, false},
		{"url-value", func(_ *VerificationCandidate, _ *url.URL, values map[string]string) {
			values["q"] = "https://example.test"
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := VerificationCandidate{Operation: Operation{RequestParams: []Param{{Name: "q", location: locationQuery}}}, Params: map[string]string{"q": ""}}
			u := &url.URL{Scheme: "https", Host: "apis.data.go.kr", Path: "/test"}
			values := map[string]string{"q": "derived"}
			tc.change(&c, u, values)
			if RotationQueryOverlayAllowed(c, values, u) != tc.accepted {
				t.Fatal("unexpected overlay eligibility")
			}
		})
	}
}
