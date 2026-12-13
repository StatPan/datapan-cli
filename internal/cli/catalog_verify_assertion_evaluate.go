package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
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
	branches := artifact.Assertion.Branches
	if len(branches[0].ReviewRefs) != 1 {
		return false
	}
	profileKey, _, ok := parseHealthOperationPolicyPointer(branches[0].ReviewRefs[0].JSONPointer)
	if !ok || profileKey.Section != "profiles" {
		return false
	}
	profiles, _ := policyDocument["profiles"].([]any)
	if profileKey.Index >= len(profiles) {
		return false
	}
	profile, _ := profiles[profileKey.Index].(map[string]any)
	selector, _ := profile["selector"].(map[string]any)
	request, _ := profile["request"].(map[string]any)
	response, _ := request["response"].(map[string]any)
	policyBranches, _ := response["branches"].([]any)
	contract, _ := document["response_contract"].(map[string]any)
	sourceBranches, _ := contract["success_branches"].([]any)
	payload, _ := contract["payload"].(map[string]any)
	if !healthPolicyJSONValuesEqual(profile["review"], artifact.Review) ||
		selector["source_id"] != catalogDataGoSource || selector["provider"] != catalogDataGoProvider ||
		selector["protocol"] != identity.OperationIdentity.Protocol || selector["effect"] != "read_only" ||
		selector["method"] != "GET" || !catalogAssertionAuthMatches(selector["authentication"]) ||
		response["payload_kind"] != artifact.Assertion.PayloadKind ||
		payload["status"] != "documented" || payload["kind"] != artifact.Assertion.PayloadKind ||
		len(policyBranches) != len(branches) || len(sourceBranches) != len(branches) {
		return false
	}

	// Match the producer's ordered, one-to-one policy-to-source selection.
	// Every assertion branch must come from this same complete reviewed profile.
	profileRef := &healthOperationPlanEvidenceRef{JSONPointer: "#/profiles/" + strconv.Itoa(profileKey.Index)}
	used := make([]bool, len(sourceBranches))
	for index, branch := range branches {
		policyBranch, _ := policyBranches[index].(map[string]any)
		if !catalogAssertionRefsMatch(branch.ReviewRefs, policyMeta.Path, policyMeta.SHA256, "reviewed_policy", healthOperationPolicyBranchReviewRef(profileRef, index)) ||
			policyBranch["branch_id"] != branch.ID || policyBranch["classification"] != branch.Classification ||
			policyBranch["empty_result_semantics"] != branch.EmptyResultSemantics || !catalogReviewBranchMatches(policyBranch, branch) {
			return false
		}
		selected := -1
		var discriminatorPaths []string
		for sourceIndex, value := range sourceBranches {
			if used[sourceIndex] {
				continue
			}
			source, _ := value.(map[string]any)
			paths, matches := catalogSourceSelectorPaths(source, artifact.Assertion.PayloadKind, branch.Selector, policyBranch)
			if matches {
				if selected != -1 {
					return false
				}
				selected, discriminatorPaths = sourceIndex, paths
			}
		}
		if selected < 0 || !catalogSourceBranchMatches(artifact.DocumentEvidence, sourceBranches[selected].(map[string]any), selected, branch, discriminatorPaths) {
			return false
		}
		used[selected] = true
	}
	return true
}

func catalogAssertionRefsMatch(refs []healthOperationPlanEvidenceRef, path, digest, kind string, pointers ...string) bool {
	if len(refs) != len(pointers) {
		return false
	}
	expected := make(map[string]int, len(pointers))
	for _, pointer := range pointers {
		expected[pointer]++
	}
	for _, ref := range refs {
		if ref.ArtifactPath != path || !strings.EqualFold(ref.SHA256, digest) || ref.EvidenceKind != kind || expected[ref.JSONPointer] == 0 {
			return false
		}
		expected[ref.JSONPointer]--
	}
	return true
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

// The reviewed selector can permit multiple statuses. The producer compiles
// only the status of the source branch actually selected for this operation.
func catalogReviewBranchMatches(policy map[string]any, branch healthOperationResponseAssertionV2) bool {
	if len(branch.Selector.AcceptedHTTPStatusCodes) != 1 || !catalogReviewAcceptsStatus(policy, branch.Selector.AcceptedHTTPStatusCodes[0]) {
		return false
	}
	selector, _ := policy["selector"].(map[string]any)
	exact := maps.Clone(policy)
	selector = maps.Clone(selector)
	exact["selector"] = selector
	selector["accepted_http_status_codes"] = branch.Selector.AcceptedHTTPStatusCodes
	return healthOperationPolicyProfileBranchMatches(exact, branch)
}

func catalogReviewAcceptsStatus(policy map[string]any, status int) bool {
	selector, _ := policy["selector"].(map[string]any)
	statuses, _ := selector["accepted_http_status_codes"].([]any)
	return slices.ContainsFunc(statuses, func(value any) bool { return policyInt(value) == int64(status) })
}

func catalogSourceSelectorPaths(source map[string]any, payloadKind string, selector healthOperationResponseAssertionV2Selector, policy map[string]any) ([]string, bool) {
	payload, _ := source["payload"].(map[string]any)
	shape, _ := source["schema_shape"].(map[string]any)
	root, _ := source["root_shape"].(map[string]any)
	if !catalogReviewAcceptsStatus(policy, int(policyInt(source["http_status_code"]))) || payload["status"] != "documented" || payload["kind"] != payloadKind ||
		shape["status"] != "complete" || !catalogSourceHasRefs(shape) || root["status"] != "documented" || root["kind"] != selector.RootKind ||
		!healthPolicyJSONValuesEqual(root["qname"], selector.RootQName) {
		return nil, false
	}
	paths := make([]string, 0, len(selector.Discriminators))
	for _, discriminator := range selector.Discriminators {
		path := catalogSourceDiscriminatorPath(source, discriminator)
		if path == "" {
			return nil, false
		}
		paths = append(paths, path)
	}
	return paths, true
}

// Mirror the compiler's documented_fields, required_fields, then
// member_shape_selectors precedence when identifying the exact cited fact.
func catalogSourceDiscriminatorPath(source map[string]any, discriminator healthOperationResponseAssertionV2Discriminator) string {
	for _, kind := range []string{"documented_fields", "required_fields", "member_shape_selectors"} {
		fields, _ := source[kind].([]any)
		for index, value := range fields {
			field, _ := value.(map[string]any)
			if !healthPolicyJSONValuesEqual(field["path"], discriminator.Path) {
				continue
			}
			path := "/" + kind + "/" + strconv.Itoa(index)
			if discriminator.Predicate == "absent" && kind == "member_shape_selectors" && field["status"] == "not_present" {
				return path
			}
			if field["status"] != "documented" && field["status"] != "required" {
				continue
			}
			if discriminator.Predicate == "present" {
				return path
			}
			if field["value_type"] != discriminator.ValueType {
				continue
			}
			if discriminator.Predicate == "node_type" {
				return path
			}
			values, _ := field["enum_values"].([]any)
			if _, exists := field["enum_values"]; !exists {
				values, _ = field["values"].([]any)
			}
			if discriminator.Predicate == "equals_any" && len(values) > 0 && !slices.ContainsFunc(discriminator.Values, func(want json.RawMessage) bool {
				return !slices.ContainsFunc(values, func(v any) bool { return healthPolicyJSONValuesEqual(v, want) })
			}) {
				return path
			}
		}
	}
	return ""
}

func catalogSourceBranchMatches(document healthOperationPlanArtifactRef, source map[string]any, sourceIndex int, branch healthOperationResponseAssertionV2, discriminatorPaths []string) bool {
	base := "#/response_contract/success_branches/" + strconv.Itoa(sourceIndex)
	matches := func(refs []healthOperationPlanEvidenceRef, pointers ...string) bool {
		return catalogAssertionRefsMatch(refs, document.Path, document.SHA256, "operation_document", pointers...)
	}
	if policyInt(source["http_status_code"]) != int64(branch.Selector.AcceptedHTTPStatusCodes[0]) || !matches(branch.HTTPStatusSourceRefs, base+"/http_status_code") {
		return false
	}
	expected := []string{base, base + "/payload", base + "/schema_shape", base + "/root_shape"}
	for index, path := range discriminatorPaths {
		pointer := base + path
		if !catalogSourceFieldMatchesBranch(source, path) || !matches(branch.Selector.Discriminators[index].SourceRefs, pointer) {
			return false
		}
		expected = append(expected, pointer)
	}
	for _, field := range branch.RequiredFields {
		path := catalogSourceRequiredFieldPath(source, field)
		if path == "" || !catalogSourceFieldMatchesBranch(source, path) || !matches(field.SourceRefs, base+path) {
			return false
		}
		expected = append(expected, base+path)
	}
	collection, _ := source["result_collection"].(map[string]any)
	if branch.ResultCollection != nil {
		if !catalogSourceCollectionMatches(collection, branch.ResultCollection) || !matches(branch.ResultCollection.SourceRefs, base+"/result_collection") {
			return false
		}
		expected = append(expected, base+"/result_collection")
	} else if collection != nil && collection["status"] != "not_applicable" {
		return false
	}
	return matches(branch.SourceRefs, expected...) && catalogSourceResultCodesMatch(branch, source, base, matches)
}

// Check the exact fact selected by the producer, rather than falling back to
// a different same-path fact if the cited row lacks branch provenance.
func catalogSourceFieldMatchesBranch(source map[string]any, path string) bool {
	value, _ := healthJSONPointer(source, "#"+path)
	fact, _ := value.(map[string]any)
	return policyInt(fact["http_status_code"]) == policyInt(source["http_status_code"]) &&
		healthPolicyJSONValuesEqual(fact["schema_variant"], source["schema_variant"]) && catalogSourceHasRefs(fact)
}

func catalogSourceHasRefs(fact map[string]any) bool {
	refs, _ := fact["source_refs"].([]any)
	// The document schema checks locator shape; also require a meaningful
	// citation rather than a structurally valid empty or whitespace label.
	return len(refs) > 0 && !slices.ContainsFunc(refs, func(value any) bool {
		ref, _ := value.(map[string]any)
		locator, _ := ref["locator"].(map[string]any)
		return strings.TrimSpace(policyString(ref["evidence_kind"])) == "" || strings.TrimSpace(policyString(locator["source_id"])) == ""
	})
}

func catalogSourceRequiredFieldPath(source map[string]any, field healthOperationResponseAssertionV2Field) string {
	for _, kind := range []string{"documented_fields", "required_fields"} {
		fields, _ := source[kind].([]any)
		pointer := ""
		for index, value := range fields {
			fact, _ := value.(map[string]any)
			if !catalogSourceHasRefs(fact) || (fact["status"] != "documented" && !(kind == "required_fields" && fact["status"] == "required")) ||
				fact["value_type"] != field.ValueType || !healthPolicyJSONValuesEqual(fact["path"], field.Path) {
				continue
			}
			if pointer != "" {
				return "" // Ambiguous documented fact.
			}
			pointer = "/" + kind + "/" + strconv.Itoa(index)
		}
		if pointer != "" {
			return pointer
		}
	}
	return ""
}

func catalogSourceCollectionMatches(source map[string]any, collection *healthOperationResponseAssertionV2Collection) bool {
	if source["status"] != "documented" || source["value_type"] != collection.ValueType ||
		!healthPolicyJSONValuesEqual(source["path"], collection.Path) ||
		!healthPolicyJSONValuesEqual(source["container_path"], collection.ContainerPath) ||
		!healthPolicyJSONValuesEqual(source["item_path"], collection.ItemPath) {
		return false
	}
	if collection.ContainerCardinality == nil {
		return true
	}
	cardinality, _ := source["container_cardinality"].(map[string]any)
	return cardinality["status"] == "documented" && healthPolicyJSONValuesEqual(map[string]any{
		"minimum": cardinality["minimum"], "maximum": cardinality["maximum"],
	}, collection.ContainerCardinality)
}

func catalogSourceResultCodesMatch(branch healthOperationResponseAssertionV2, source map[string]any, base string, matches func([]healthOperationPlanEvidenceRef, ...string) bool) bool {
	fact, _ := source["provider_result_codes"].(map[string]any)
	pointer := base + "/provider_result_codes"
	codes := branch.ProviderResultCodes
	if branch.ProviderResultCodeStatus == "none_by_policy" {
		inventory, _ := source["coded_result_field_inventory"].(map[string]any)
		candidates, _ := inventory["candidates"].([]any)
		return codes == nil && inventory["status"] == "documented" && catalogSourceHasRefs(inventory) && candidates != nil && len(candidates) == 0 &&
			matches(branch.ProviderResultCodeEvidenceRefs, base+"/schema_shape", base+"/coded_result_field_inventory")
	}
	if !catalogSourceHasRefs(fact) || !matches(branch.ProviderResultCodeEvidenceRefs, pointer) {
		return false
	}
	if codes == nil {
		return branch.ProviderResultCodeStatus == "not_applicable" && fact["status"] == "not_applicable"
	}
	if !matches(codes.SourceRefs, pointer) || fact["value_type"] != codes.ValueType || !healthPolicyJSONValuesEqual(fact["path"], codes.Path) {
		return false
	}
	field := "success_values"
	want := codes.SuccessValues
	if branch.Classification == "provider_error" {
		field, want = "error_values", codes.ErrorValues
	}
	values, _ := fact[field].(map[string]any)
	if !catalogSourceHasRefs(values) {
		return false
	}
	switch codes.Basis {
	case "documented_code_map":
		if branch.ProviderResultCodeStatus != "documented" || fact["status"] != "documented" || fact["evidence_strength"] != "explicit_documentation" || values["status"] != "documented" {
			return false
		}
	case "official_success_example":
		if branch.ProviderResultCodeStatus != "expected_success_example" || branch.Classification != "success" || fact["status"] != "example_only" || fact["evidence_strength"] != "official_success_example" || values["status"] != "example_only" {
			return false
		}
	default:
		return false
	}
	classes, _ := fact["error_classes"].([]any)
	if len(classes) != len(codes.ErrorClasses) {
		return false
	}
	for index, class := range codes.ErrorClasses {
		sourceClass, _ := classes[index].(map[string]any)
		if sourceClass["category"] != class.Category || !healthPolicyJSONValuesEqual(sourceClass["value"], class.Value) ||
			!matches(class.SourceRefs, pointer+"/error_classes/"+strconv.Itoa(index)) {
			return false
		}
	}
	return healthPolicyJSONValuesEqual(values["values"], want)
}
