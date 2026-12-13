package cli

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/StatPan/datapan-cli/internal/datago"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

type catalogVerifyAssertion struct {
	assertion *healthNormalizedResponseAssertion
	reason    string
}

func (r *catalogAssertionRegistry) loadAssertion(meta releaseManifestArtifact, identity healthOperationPlanRecord) catalogVerifyAssertion {
	unavailable := catalogVerifyAssertion{reason: catalogBindingUnavailable}
	data, err := r.readArtifact(meta, healthOperationResponseAssertionMaxBytes)
	var artifact healthOperationResponseAssertionV2Artifact
	if err != nil || validateHealthOperationResponseAssertionArtifactSchema(data) != nil || json.Unmarshal(data, &artifact) != nil || !healthResponseAssertionIdentityMatchesPlan(artifact, identity) {
		return unavailable
	}
	for _, field := range []string{"review_ref", "reviewed_by", "rationale"} {
		if strings.TrimSpace(policyString(artifact.Review[field])) == "" {
			return unavailable
		}
	}
	documentMeta := r.artifacts[artifact.DocumentEvidence.Path]
	if documentMeta.Kind != "operation_document_evidence" || !catalogArtifactRefMatches(documentMeta, artifact.DocumentEvidence) {
		return unavailable
	}
	documentData, err := r.readArtifact(documentMeta, healthOperationDocumentEvidenceMaxBytes)
	if err != nil {
		return unavailable
	}
	document, err := decodeHealthOperationDocumentEvidence(documentData)
	if err != nil || validateHealthOperationDocumentEvidenceIdentity(document, identity) != nil {
		return unavailable
	}
	decoder := json.NewDecoder(bytes.NewReader(documentData))
	decoder.UseNumber()
	if decoder.Decode(&document) != nil || !r.validAssertionEvidence(artifact, document, identity) {
		return unavailable
	}
	assertion, err := normalizeHealthOperationResponseAssertionV2(artifact.Assertion)
	if err != nil || validateHealthNormalizedResponseAssertion(assertion) != nil {
		return unavailable
	}
	return catalogVerifyAssertion{assertion: &assertion}
}

func (r *catalogAssertionRegistry) validAssertionEvidence(artifact healthOperationResponseAssertionV2Artifact, document map[string]any, identity healthOperationPlanRecord) bool {
	if len(artifact.Assertion.Branches) == 0 {
		return true // Observation-only mode has no branch evidence or success predicate.
	}
	policyMeta := r.artifacts[healthOperationPolicyArtifactPath]
	data, err := r.readArtifact(policyMeta, healthOperationPolicyMaxBytes)
	if policyMeta.Kind != "operation_observation_policy" || err != nil || preflightHealthJSONWithLimits(data, healthOperationPolicyMaxTokens, healthOperationPolicyMaxArtifactRefs, true) != nil {
		return false
	}
	schema, err := healthOperationPolicyJSONSchema()
	if err != nil {
		return false
	}
	policy, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil || schema.Validate(policy) != nil {
		return false
	}
	policyDocument, ok := policy.(map[string]any)
	if !ok {
		return false
	}
	for index, branch := range artifact.Assertion.Branches {
		reviewBound := false
		for _, ref := range catalogAssertionBranchRefs(branch) {
			switch ref.EvidenceKind {
			case "operation_document":
				if ref.ArtifactPath != artifact.DocumentEvidence.Path || !strings.EqualFold(ref.SHA256, artifact.DocumentEvidence.SHA256) {
					return false
				}
				if _, ok := healthJSONPointer(document, ref.JSONPointer); !ok {
					return false
				}
			case "reviewed_policy":
				if ref.ArtifactPath != policyMeta.Path || !strings.EqualFold(ref.SHA256, policyMeta.SHA256) || !catalogAssertionReviewMatches(policyDocument, ref.JSONPointer, artifact, identity, index, branch) {
					return false
				}
				reviewBound = true
			default:
				return false
			}
		}
		if !reviewBound || !catalogSourceResultCodesMatch(branch, document) {
			return false
		}
	}
	return true
}

func catalogAssertionBranchRefs(branch healthOperationResponseAssertionV2) []healthOperationPlanEvidenceRef {
	var refs []healthOperationPlanEvidenceRef
	for _, list := range [][]healthOperationPlanEvidenceRef{branch.SourceRefs, branch.HTTPStatusSourceRefs, branch.ProviderResultCodeEvidenceRefs, branch.ReviewRefs} {
		refs = append(refs, list...)
	}
	for _, field := range branch.RequiredFields {
		refs = append(refs, field.SourceRefs...)
	}
	for _, discriminator := range branch.Selector.Discriminators {
		refs = append(refs, discriminator.SourceRefs...)
	}
	if codes := branch.ProviderResultCodes; codes != nil {
		refs = append(refs, codes.SourceRefs...)
		for _, class := range codes.ErrorClasses {
			refs = append(refs, class.SourceRefs...)
		}
	}
	if branch.ResultCollection != nil {
		refs = append(refs, branch.ResultCollection.SourceRefs...)
	}
	return refs
}

func catalogAssertionReviewMatches(policy map[string]any, pointer string, artifact healthOperationResponseAssertionV2Artifact, identity healthOperationPlanRecord, index int, branch healthOperationResponseAssertionV2) bool {
	key, suffix, ok := parseHealthOperationPolicyPointer(pointer)
	if !ok {
		return false
	}
	rows, _ := policy[key.Section].([]any)
	if key.Index < 0 || key.Index >= len(rows) {
		return false
	}
	row, _ := rows[key.Index].(map[string]any)
	if !healthPolicyJSONValuesEqual(row["review"], artifact.Review) {
		return false
	}
	request, _ := row["request"].(map[string]any)
	switch key.Section {
	case "profiles":
		selector, _ := row["selector"].(map[string]any)
		response, _ := request["response"].(map[string]any)
		value, found := healthJSONPointer(row, suffix)
		profileBranch, _ := value.(map[string]any)
		return found && suffix == healthOperationPolicyBranchReviewRef(&healthOperationPlanEvidenceRef{JSONPointer: "#"}, index) &&
			selector["source_id"] == catalogDataGoSource && selector["provider"] == catalogDataGoProvider && selector["protocol"] == identity.OperationIdentity.Protocol && selector["effect"] == "read_only" && selector["method"] == "GET" && catalogAssertionAuthMatches(selector["authentication"]) && response["payload_kind"] == artifact.Assertion.PayloadKind &&
			profileBranch["branch_id"] == branch.ID && profileBranch["classification"] == branch.Classification && profileBranch["empty_result_semantics"] == branch.EmptyResultSemantics && healthOperationPolicyProfileBranchMatches(profileBranch, branch)
	default:
		return false
	}
}

func catalogAssertionAuthMatches(value any) bool {
	auth, _ := value.(map[string]any)
	return auth["requirement"] == "required" && auth["mechanism"] == "service_key" && auth["placement"] == "query" && auth["parameter_name"] == "serviceKey"
}

func (a catalogVerifyAssertion) applies() bool {
	return a.assertion != nil || a.reason != ""
}

func (a catalogVerifyAssertion) apply(envelope datago.ResponseEnvelope, body []byte) datago.ResponseEnvelope {
	if !a.applies() {
		return envelope
	}
	// Export fixed reason/status labels only. The legacy ProviderStatus can
	// contain arbitrary upstream resultCode/resultMsg strings, even on 2xx.
	legacyHTML := envelope.SemanticStatus == "html_response"
	envelope.OK = false
	envelope.ProviderStatus = nil
	envelope.Message = a.reason
	envelope.SemanticStatus = "response_assertion_unproven"
	if a.assertion == nil {
		return envelope
	}
	if legacyHTML {
		envelope.Message = "response_payload_invalid"
		return envelope
	}
	response := healthHTTPResponse{StatusCode: envelope.StatusCode, ContentType: envelope.ContentType, Body: body}
	result := evaluateCatalogDeclaredCodes(*a.assertion, response)
	envelope.Message = result.ReasonCode
	switch result.Outcome {
	case healthResponseHealthy:
		envelope.OK = true
		envelope.SemanticStatus = "provider_ok"
	case healthResponseUnhealthy:
		envelope.SemanticStatus = "provider_error"
	}
	return envelope
}

func evaluateCatalogDeclaredCodes(assertion healthNormalizedResponseAssertion, response healthHTTPResponse) healthResponseAssertionResult {
	branches := assertion.Branches
	// Error codes have priority over success, even when two selectors match
	// and the full evaluator would otherwise report ambiguous. Don't require
	// success shape or an optional result collection to recognize an error.
	for _, branch := range branches {
		if branch.Classification != "provider_error" || branch.ProviderResultCodeMode != "documented" {
			continue
		}
		branch.RequiredFields = nil
		branch.ResultCollection = nil
		branch.EmptyResultSemantics = "not_applicable"
		result := evaluateHealthNormalizedResponseBranches([]healthNormalizedResponseBranch{branch}, response)
		if result.ReasonCode == "response_provider_error" {
			return result
		}
	}
	result := evaluateHealthNormalizedResponseAssertion(assertion, response)
	if result.Outcome != healthResponseHealthy {
		return result
	}
	// A code-free shape proves no provider success code. Verify that the
	// selected reviewed success branch actually required the typed value.
	for _, branch := range branches {
		if branch.Classification == "success" && (branch.ProviderResultCodeMode == "documented" || branch.ProviderResultCodeMode == "expected_success_example") && evaluateHealthNormalizedResponseBranches([]healthNormalizedResponseBranch{branch}, response).Outcome == healthResponseHealthy {
			return result
		}
	}
	return healthResponseAssertionResult{Outcome: healthResponseIndeterminate, ReasonCode: "response_provider_code_not_declared"}
}

// The pointer must name the documented code fact of the same source branch,
// not merely a valid node in a reviewed document. Compare typed values using
// the same lossless representation as the response evaluator.
func catalogSourceResultCodesMatch(branch healthOperationResponseAssertionV2, document map[string]any) bool {
	codes := branch.ProviderResultCodes
	if codes == nil {
		return true
	}
	if len(codes.SourceRefs) != 1 {
		return false
	}
	pointer := codes.SourceRefs[0].JSONPointer
	index, ok := strings.CutPrefix(pointer, "#/response_contract/success_branches/")
	if !ok {
		return false
	}
	index, ok = strings.CutSuffix(index, "/provider_result_codes")
	if n, err := strconv.Atoi(index); !ok || err != nil || n < 0 || strconv.Itoa(n) != index {
		return false
	}
	parent := strings.TrimSuffix(pointer, "/provider_result_codes")
	bound := false
	for _, ref := range branch.SourceRefs {
		bound = bound || ref.JSONPointer == parent
	}
	for _, ref := range branch.ProviderResultCodeEvidenceRefs {
		if ref.JSONPointer != pointer {
			return false
		}
	}
	if !bound || len(branch.ProviderResultCodeEvidenceRefs) == 0 {
		return false
	}
	value, _ := healthJSONPointer(document, pointer)
	fact, _ := value.(map[string]any)
	if fact["value_type"] != codes.ValueType || !healthPolicyJSONValuesEqual(fact["path"], codes.Path) {
		return false
	}
	field := "success_values"
	want := codes.SuccessValues
	if branch.Classification == "provider_error" {
		field, want = "error_values", codes.ErrorValues
	}
	values, _ := fact[field].(map[string]any)
	switch codes.Basis {
	case "documented_code_map":
		if fact["status"] != "documented" || fact["evidence_strength"] != "explicit_documentation" || values["status"] != "documented" {
			return false
		}
	case "official_success_example":
		if branch.Classification != "success" || fact["status"] != "example_only" || fact["evidence_strength"] != "official_success_example" || values["status"] != "example_only" {
			return false
		}
	default:
		return false
	}
	return healthPolicyJSONValuesEqual(values["values"], want)
}
