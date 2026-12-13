package datago

import (
	"net/url"
	"strings"
	"unicode"
)

// RotationQueryOverlayAllowed checks only local request placement and
// conflicts. Registry owns the provenance, allowed values and rights policy.
func RotationQueryOverlayAllowed(candidate VerificationCandidate, overlay map[string]string, endpoint *url.URL) bool {
	query, err := url.ParseQuery(endpoint.RawQuery)
	if err != nil {
		return false
	}
	declared := make(map[string][]Param)
	for _, param := range candidate.Operation.RequestParams {
		key := rotationNameKey(param.Name)
		declared[key] = append(declared[key], param)
	}
	used := make(map[string]bool, len(overlay))
	for name, value := range overlay {
		key := rotationNameKey(name)
		params := declared[key]
		if !rotationSafeQueryName(name) || rotationRestrictedName(name) || used[key] || len(params) != 1 ||
			strings.TrimSpace(value) != value || value == "" || strings.ContainsFunc(value, unicode.IsControl) || strings.Contains(value, "://") {
			return false
		}
		param := params[0]
		if param.Name != name || (param.location != locationQuery && param.location != locationAbsent) ||
			(param.auth != flagAbsent && param.auth != flagFalse) {
			return false
		}
		used[key] = true
		for existing := range query {
			if rotationNameKey(existing) == key {
				return false
			}
		}
		if rotationConflictingInput(candidate.Operation.DefaultParams, name, value, false) ||
			rotationConflictingInput(candidate.Params, name, value, true) {
			return false
		}
		if smoke := candidate.Spec.Smoke; smoke != nil && (smoke.Operation == "" || smoke.Operation == candidate.Operation.Name) {
			for existing := range smoke.Params {
				if rotationNameKey(existing) == key {
					return false
				}
			}
		}
	}
	return true
}

func rotationConflictingInput(params map[string]string, name, value string, allowEmpty bool) bool {
	for existing, prior := range params {
		if rotationNameKey(existing) == rotationNameKey(name) && (existing != name || (prior != value && !(allowEmpty && prior == ""))) {
			return true
		}
	}
	return false
}

// RotationExactQueryValue rejects duplicates of the intended decoded key or
// aliases of it in the actual request, rather than taking only the first.
func RotationExactQueryValue(query url.Values, name string) (string, bool) {
	values := query[name]
	if len(values) != 1 {
		return "", false
	}
	key := rotationNameKey(name)
	for candidate := range query {
		if candidate != name && rotationNameKey(candidate) == key {
			return "", false
		}
	}
	return values[0], true
}

func rotationSafeQueryName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "&=%?#/\\{}") &&
		!strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func rotationNameKey(name string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, name)
}

func rotationRestrictedName(name string) bool {
	if field, ok := strings.CutPrefix(name, "cond["); ok {
		name, _, _ = strings.Cut(field, "::")
	}
	if verificationAuthParam(name) {
		return true
	}
	switch rotationNameKey(name) {
	case "servicekey", "apikey", "authapikey", "authkey", "authorization", "authentication", "token", "accesstoken", "refreshtoken", "bearertoken", "apitoken", "xapikey", "subscriptionkey", "assertion", "signature", "sessionid", "password", "secret", "clientsecret", "clientid", "clientkey", "keyid", "credential", "key", "crtfc", "crtfckey", "crtfckeyid", "cookie", "setcookie", "host", "hostname", "port", "scheme", "protocol", "url", "uri", "endpoint", "path", "method", "httpmethod", "header", "headers", "redirect", "redirecturi", "callback", "callbackurl":
		return true
	}
	return false
}
