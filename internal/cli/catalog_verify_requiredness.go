package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/StatPan/datapan-cli/internal/datago"
)

const (
	catalogRequirednessPath        = "contracts/official-request-requiredness/49090621613.json"
	catalogRequirednessSHA256      = "5145af7fb9b17fe5a7a6c3bd7b53deac5f0c2720283124bf04aab0860bab9c65"
	catalogRequirednessUnavailable = "request_parameter_requiredness_binding_unavailable"
	catalogConditionalRequiredness = "conditional_request_parameter_requirements"
)

type catalogRequirednessIndex struct {
	digest string
	rows   map[catalogOperationKey]catalogRequirednessProof
}

type catalogRequirednessProof struct {
	Dataset          string `json:"dataset_id"`
	Sequence         string `json:"operation_seq"`
	OperationID      string `json:"operation_id"`
	OperationPointer string `json:"operation_pointer"`
	Scope            string `json:"scope_sha256"`
	Parameters       map[string]struct {
		Location string `json:"location"`
		Pointer  string `json:"pointer"`
		Required *bool  `json:"required"`
	} `json:"parameters"`
	Conditional json.RawMessage `json:"conditional_requirement_hint"`
}

type catalogRequirednessDiagnostic struct {
	DatasetID   string                                  `json:"dataset_id"`
	Operation   string                                  `json:"operation"`
	OperationID string                                  `json:"operation_id,omitempty"`
	ProofSHA256 string                                  `json:"proof_sha256,omitempty"`
	Parameters  map[string]datago.ParameterRequiredness `json:"parameters,omitempty"`
	Conditional []string                                `json:"conditional_parameters,omitempty"`
	Missing     []string                                `json:"missing_params,omitempty"`
	SkipReason  string                                  `json:"skip_reason,omitempty"`
}

func (r *catalogAssertionRegistry) loadRequiredness() catalogRequirednessIndex {
	artifact := r.artifacts[catalogRequirednessPath]
	// A replacement proof at this fixed path must not acquire authority
	// merely by updating the release manifest on disk.
	if artifact.Kind != "provenance" || !strings.EqualFold(artifact.SHA256, catalogRequirednessSHA256) {
		return catalogRequirednessIndex{}
	}
	data, err := r.readArtifact(artifact, 4<<20)
	if err != nil {
		return catalogRequirednessIndex{}
	}
	return decodeCatalogRequiredness(data, artifact.SHA256)
}

func decodeCatalogRequiredness(data []byte, digest string) catalogRequirednessIndex {
	if preflightHealthJSONWithLimits(data, 500_000, 0, true) != nil {
		return catalogRequirednessIndex{}
	}
	var doc struct {
		Schema   string                     `json:"schema_version"`
		Rows     []catalogRequirednessProof `json:"operations"`
		Captures map[string]struct {
			URL       string  `json:"url"`
			SHA256    string  `json:"sha256"`
			Retrieved string  `json:"retrieved_at"`
			Range     []int64 `json:"swagger_byte_range"`
		} `json:"captures"`
	}
	if json.Unmarshal(data, &doc) != nil || doc.Schema != "datapan.official-request-requiredness.v1" {
		return catalogRequirednessIndex{}
	}
	rows := make(map[catalogOperationKey]catalogRequirednessProof, len(doc.Rows))
	for _, row := range doc.Rows {
		key := catalogOperationKey{row.Dataset, row.Sequence}
		if _, duplicate := rows[key]; duplicate || !catalogDecimal(row.Dataset) || !catalogDecimal(row.Sequence) {
			return catalogRequirednessIndex{}
		}
		capture := doc.Captures[row.Dataset]
		_, timeErr := time.Parse(time.RFC3339Nano, capture.Retrieved)
		if capture.URL != "https://www.data.go.kr/data/"+row.Dataset+"/openapi.do" || !validSHA256Digest(capture.SHA256) || timeErr != nil || len(capture.Range) != 2 || capture.Range[0] < 0 || capture.Range[0] >= capture.Range[1] {
			// Keep the selector so an invalid capture cannot become an absence.
			row.Scope = ""
		}
		rows[key] = row
	}
	return catalogRequirednessIndex{digest: strings.ToLower(digest), rows: rows}
}

func catalogDecimal(value string) bool {
	return value != "" && strings.Trim(value, "0123456789") == ""
}

func (p catalogRequirednessProof) queryFlags() (map[string]bool, []string, bool) {
	path, get := strings.CutSuffix(p.OperationPointer, "/get")
	if !get || !strings.HasPrefix(path, "#/paths/") || len(path) <= len("#/paths/") || len(p.Parameters) == 0 {
		return nil, nil, false
	}
	flags := make(map[string]bool, len(p.Parameters))
	for name, fact := range p.Parameters {
		if name == "" || fact.Location != "query" || fact.Required == nil || !catalogRequirednessPointer(fact.Pointer, path, "required") {
			return nil, nil, false
		}
		flags[name] = *fact.Required
	}
	var conditional []string
	if len(p.Conditional) != 0 {
		var hints []struct {
			Parameter string `json:"parameter"`
			Pointer   string `json:"pointer"`
		}
		if json.Unmarshal(p.Conditional, &hints) != nil || len(hints) == 0 {
			return nil, nil, false
		}
		for _, hint := range hints {
			if _, ok := flags[hint.Parameter]; !ok || (!catalogRequirednessPointer(hint.Pointer, path, "description") && !strings.HasPrefix(hint.Pointer, "#/swaggerOprtinVOs/")) {
				return nil, nil, false
			}
			if !slices.Contains(conditional, hint.Parameter) {
				conditional = append(conditional, hint.Parameter)
			}
		}
		slices.Sort(conditional)
	}
	return flags, conditional, true
}

func catalogRequirednessPointer(pointer, path, field string) bool {
	for _, prefix := range []string{path + "/parameters/", path + "/get/parameters/"} {
		if tail, ok := strings.CutPrefix(pointer, prefix); ok {
			index, ok := strings.CutSuffix(tail, "/"+field)
			return ok && catalogDecimal(index)
		}
	}
	return false
}

// requirednessFor is used for the no-values candidate plan and for execution.
// Failure blocks before any credential lookup, adapter dispatch or HTTP call.
func (r *catalogAssertionRegistry) requirednessFor(candidate *datago.VerificationCandidate) (catalogRequirednessDiagnostic, bool) {
	diagnostic := catalogRequirednessDiagnostic{DatasetID: candidate.Spec.ID, Operation: candidate.Operation.Name}
	key, keyOK := catalogCandidateOperationKey(candidate.Spec, candidate.Operation)
	var op catalogManifestOperation
	var bound bool
	if r != nil && r.provenanceBatch {
		// A projected row cannot prove its own lack of metadata. Bind it
		// before fallback, including when the projection stripped its key.
		_, op, bound = r.boundOperation(candidate.Spec, candidate.Operation)
		if r.batch == nil || !bound {
			diagnostic.SkipReason = catalogRequirednessUnavailable
			return diagnostic, false
		}
	}
	var proof catalogRequirednessProof
	var selected, canonicalHasFlags bool
	if r != nil && keyOK {
		proof, selected = r.requiredness.rows[key]
		if canonical, ok := r.canonical[key]; ok {
			canonicalHasFlags = datago.HasCatalogRequiredness(canonical.Operations[0])
		}
	}
	// A broken release that advertises provenance but authenticates neither
	// proof nor canonical source cannot establish that this row is legacy.
	var cannotEstablishAbsence bool
	if r != nil && candidate.DependencyClass == "data_go_kr_gateway" {
		_, advertised := r.artifacts[catalogRequirednessPath]
		cannotEstablishAbsence = advertised && r.canonical == nil && r.requiredness.rows == nil
	}
	usesMetadata := selected || canonicalHasFlags || datago.HasCatalogRequiredness(candidate.Operation) || cannotEstablishAbsence
	var flags map[string]bool
	if usesMetadata {
		if !bound {
			_, op, bound = r.boundOperation(candidate.Spec, candidate.Operation)
		}
		var valid bool
		flags, diagnostic.Conditional, valid = proof.queryFlags()
		if !selected || !bound || !valid || op.ID != proof.OperationID || op.Protocol != "REST" || op.Transport.Method != "GET" || candidate.DependencyClass != "data_go_kr_gateway" || r.requirednessScopes[key] == "" || r.requirednessScopes[key] != proof.Scope {
			diagnostic.Conditional = nil
			diagnostic.SkipReason = catalogRequirednessUnavailable
			return diagnostic, false
		}
		diagnostic.OperationID = op.ID
		diagnostic.ProofSHA256 = r.requiredness.digest
	}
	var valid bool
	diagnostic.Parameters, valid = datago.CatalogVerificationRequiredness(candidate, flags)
	if !valid {
		diagnostic.SkipReason = catalogRequirednessUnavailable
		return diagnostic, false
	}
	diagnostic.Missing = candidate.MissingParams
	diagnostic.SkipReason = candidate.SkipReason
	if len(diagnostic.Conditional) != 0 {
		diagnostic.SkipReason = catalogConditionalRequiredness
		return diagnostic, false
	}
	return diagnostic, true
}
