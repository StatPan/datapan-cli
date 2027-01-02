package datago

import (
	"encoding/json"
	"strings"
)

// These wire fields are intentionally not marshalled into existing CLI payloads.
// Track presence and invalidity separately so null, non-booleans and duplicate
// declarations cannot be mistaken for omissions or silently overwrite a flag.
type parameterFlag uint8

const (
	flagAbsent parameterFlag = iota
	flagFalse
	flagTrue
	flagInvalid
)

func (f *parameterFlag) UnmarshalJSON(data []byte) error {
	switch {
	case *f != flagAbsent:
		*f = flagInvalid
	case string(data) == "false":
		*f = flagFalse
	case string(data) == "true":
		*f = flagTrue
	default:
		*f = flagInvalid
	}
	return nil
}

type parameterLocation uint8

const (
	locationAbsent parameterLocation = iota
	locationQuery
	locationPath
	locationInvalid
)

func (l *parameterLocation) UnmarshalJSON(data []byte) error {
	var value string
	switch {
	case *l != locationAbsent || json.Unmarshal(data, &value) != nil:
		*l = locationInvalid
	case value == "query":
		*l = locationQuery
	case value == "path":
		*l = locationPath
	default:
		*l = locationInvalid
	}
	return nil
}

// DeclaredOptional reports an exact registry "required": false declaration.
func (p Param) DeclaredOptional() bool { return p.required == flagFalse }

// DeclaredRequired reports an exact registry "required": true declaration.
func (p Param) DeclaredRequired() bool { return p.required == flagTrue }

func (p *Param) UnmarshalJSON(data []byte) error {
	type plain Param
	var wire struct {
		plain
		Required parameterFlag     `json:"required"`
		Auth     parameterFlag     `json:"auth"`
		Location parameterLocation `json:"location"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*p = Param(wire.plain)
	p.required, p.auth, p.location = wire.Required, wire.Auth, wire.Location
	if p.required != flagAbsent {
		// The canonical wire spelling is exact, unlike struct field matching.
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		if _, exact := fields["required"]; !exact {
			p.required = flagInvalid
		}
	}
	return nil
}

type ParameterRequiredness struct {
	Required bool   `json:"required"`
	Source   string `json:"source"`
}

// CatalogVerificationRequiredness overlays the legacy input plan only after all
// canonical query flags and the selected proof agree. A nil proof is valid only
// if the operation has no explicit query flags. Auth remains caller-owned.
func CatalogVerificationRequiredness(candidate *VerificationCandidate, proof map[string]bool) (map[string]ParameterRequiredness, bool) {
	params := candidate.Operation.RequestParams
	trace := make(map[string]ParameterRequiredness, len(params))
	seen := make(map[string]bool, len(params))
	remaining := len(proof)
	for _, p := range params {
		name := strings.TrimSpace(p.Name)
		strict := p.required != flagAbsent || len(proof) != 0
		if p.required == flagInvalid || (strict && (p.location == locationInvalid || p.auth == flagInvalid)) {
			return nil, false
		}
		if len(proof) != 0 && p.auth == flagTrue && !verificationAuthParam(name) {
			return nil, false
		}
		flag, proved := proof[p.Name]
		declared := p.required != flagAbsent && p.location != locationPath
		if declared != proved || (proved && (name == "" || name != p.Name || flag != (p.required == flagTrue))) {
			return nil, false
		}
		folded := strings.ToLower(name)
		if prior, exists := seen[folded]; exists && (prior || proved) {
			return nil, false
		}
		seen[folded] = proved
		if proved {
			remaining--
		}
		if name == "" || verificationAuthParam(name) || p.auth == flagTrue || p.location == locationPath {
			continue
		}
		decision := ParameterRequiredness{Required: !isProbablyOptionalParam(name), Source: "legacy_heuristic"}
		if proved {
			decision = ParameterRequiredness{Required: flag, Source: "registry"}
		}
		trace[name] = decision
	}
	if remaining != 0 {
		return nil, false
	}
	if len(proof) == 0 {
		return trace, true // Exact legacy params, missing order and skip behavior.
	}

	for name := range candidate.Params {
		if verificationAuthParam(name) {
			delete(candidate.Params, name)
		}
	}

	// Preserve actual smoke and operation defaults and existing bounded paging.
	// Do not insert other heuristic defaults or blanks for official optional fields.
	candidate.MissingParams = nil
	for _, p := range params {
		name := strings.TrimSpace(p.Name)
		if name == "" || verificationAuthParam(name) {
			continue
		}
		if flag, proved := proof[name]; proved && !flag && !verificationPagingParam(name) {
			_, hasDefault := candidate.Operation.DefaultParams[name]
			var hasSmoke bool
			if smoke := candidate.Spec.Smoke; smoke != nil && (smoke.Operation == "" || smoke.Operation == candidate.Operation.Name) {
				_, hasSmoke = smoke.Params[name]
			}
			if !hasDefault && !hasSmoke {
				delete(candidate.Params, name)
			}
		}
		required := trace[name].Required
		if p.location == locationPath {
			// Path parameters remain entirely on the legacy path.
			required = !isProbablyOptionalParam(name)
		}
		if required && strings.TrimSpace(candidate.Params[name]) == "" {
			candidate.MissingParams = append(candidate.MissingParams, name)
		}
	}
	candidate.SkipReason = VerificationSkipReason(*candidate)
	return trace, true
}

func HasCatalogRequiredness(op Operation) bool {
	for _, p := range op.RequestParams {
		if p.required == flagInvalid || (p.required != flagAbsent && p.location != locationPath) {
			return true
		}
	}
	return false
}

func verificationPagingParam(name string) bool {
	switch normalizeParamName(name) {
	case "pageno", "page_no", "page", "pageindex", "page_index",
		"numofrows", "num_of_rows", "rows", "perpage", "per_page", "pagesize", "page_size", "limit":
		return true
	default:
		return false
	}
}

func verificationAuthParam(name string) bool {
	switch normalizeParamName(name) {
	case "authorization", "crtfc_key", "crtfc_key_id":
		return true
	default:
		return isAuthParam(name)
	}
}
