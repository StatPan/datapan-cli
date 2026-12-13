package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/StatPan/datapan-cli/internal/datago"
)

const (
	rotationParamsRejected = "rotation_derived_params_rejected"
	rotationParamsMissing  = "rotation_derived_params_incomplete"
)

// The queue orders the issued plan, while canonical file order determines
// report indices. Resolve the two orders by exact manifest operation ID.
func bindRotationShard(path string, r *catalogAssertionRegistry, plan rotationPlan, candidates []datago.VerificationCandidate) ([]rotationOperation, error) {
	_, batchDir := catalogAssertionLayout(path)
	if r == nil || !r.ready || r.batch == nil {
		return nil, errRotationBinding
	}
	var selection struct {
		ShardIndex *int `json:"shard_index"`
		ShardCount int  `json:"shard_count"`
		BatchSize  int  `json:"batch_size"`
		Selected   int  `json:"selected_operations"`
	}
	if filepath.Base(batchDir) != "shard-"+strconv.Itoa(plan.Context.ShardIndex) ||
		json.Unmarshal(r.batch.Selection, &selection) != nil || selection.ShardIndex == nil || *selection.ShardIndex != plan.Context.ShardIndex ||
		selection.ShardCount <= plan.Context.ShardIndex || selection.Selected != len(candidates) || selection.BatchSize != len(candidates) ||
		!validSHA256Digest(r.batch.Snapshot.Source) || !validSHA256Digest(r.batch.Snapshot.Operation) ||
		len(r.batch.Operations) != len(candidates) || len(plan.Operations) != len(candidates) {
		return nil, errRotationBinding
	}
	byKey := make(map[catalogOperationKey]catalogManifestOperation, len(candidates))
	seenIDs := make(map[string]bool, len(candidates))
	seenResults := make(map[[2]string]bool, len(candidates))
	inReportOrder := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		key, operation, bound := r.boundOperation(candidate.Spec, candidate.Operation)
		resultKey := [2]string{candidate.Spec.ID, candidate.Operation.Name}
		if !bound || seenIDs[operation.ID] || seenResults[resultKey] {
			return nil, errRotationBinding
		}
		seenIDs[operation.ID], seenResults[resultKey] = true, true
		byKey[key] = operation
		inReportOrder = append(inReportOrder, operation.ID)
	}
	byID := make(map[string]rotationOperation, len(candidates))
	for i, row := range r.batch.Operations {
		key := catalogOperationKey{row.Dataset, row.Upstream}
		operation, found := byKey[key]
		binding := row.Binding // Identity and snapshot are checked by boundOperation.
		if !found || operation.ID != plan.Operations[i].ID || binding == nil || binding.UpstreamAPIID == "" ||
			!validSHA256Digest(binding.SourceIdentitySHA256) || !validSHA256Digest(binding.MethodActionSHA256) ||
			!validSHA256Digest(binding.ParameterContractSHA256) || !validSHA256Digest(binding.ContractSHA256) ||
			binding.SourceSnapshotSHA256 != r.batch.Snapshot.Source || binding.OperationManifestSHA256 != r.batch.Snapshot.Operation ||
			binding.RunID != "" || binding.PlanSHA256 != "" {
			return nil, errRotationBinding
		}
		delete(byKey, key)
		byID[operation.ID] = plan.Operations[i]
	}
	ordered := make([]rotationOperation, len(candidates))
	for i, id := range inReportOrder {
		ordered[i] = byID[id]
	}
	return ordered, nil
}

func loadRotationProjection(path string) (datago.Registry, map[catalogOperationKey]string, error) {
	data, err := readRotationFile(path, 16<<20)
	if err != nil || !rotationStrictJSON(data, 2_000_000) {
		return datago.Registry{}, nil, errRotationBinding
	}
	var raw []json.RawMessage
	if json.Unmarshal(data, &raw) != nil || len(raw) == 0 {
		return datago.Registry{}, nil, errRotationBinding
	}
	projection := make(map[catalogOperationKey]string)
	specs := make([]datago.Spec, len(raw))
	for i, document := range raw {
		spec := &specs[i]
		rows := rotationRowDigests(document)
		if json.Unmarshal(document, spec) != nil || len(spec.Operations) == 0 || len(spec.Operations) != len(rows) {
			return datago.Registry{}, nil, errRotationBinding
		}
		for j, op := range spec.Operations {
			key, ok := catalogCandidateOperationKey(*spec, op)
			if !ok || projection[key] != "" {
				return datago.Registry{}, nil, errRotationBinding
			}
			projection[key] = rows[j]
		}
	}
	return datago.NewRegistry(specs), projection, nil
}

// Bind the complete raw canonical row, including fields older CLI types do
// not decode. Only the operation list is narrowed, just like the producer.
func rotationRowDigests(raw []byte) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var spec map[string]any
	if dec.Decode(&spec) != nil {
		return nil
	}
	ops, _ := spec["operations"].([]any)
	delete(spec, "operations")
	specSHA := catalogScopeSHA(catalogScopeJSON(spec))
	rows := make([]string, len(ops))
	for i, op := range ops {
		rows[i] = specSHA + catalogScopeSHA(catalogScopeJSON(op))
	}
	return rows
}

func rotationCandidateInputs(candidate *datago.VerificationCandidate, op rotationOperation) bool {
	endpoint, err := url.Parse(candidate.Operation.Endpoint)
	if err != nil || !datago.RotationQueryOverlayAllowed(*candidate, op.Params, endpoint) {
		return false
	}
	// Only request-local state is replaced. Canonical Specs/Operations and all
	// their original defaults still reach the assertion binding unchanged.
	candidate.Params = maps.Clone(candidate.Params)
	maps.Copy(candidate.Params, op.Params)
	candidate.MissingParams = remainingMissingParams(candidate.MissingParams, candidate.Params)
	candidate.SkipReason = datago.VerificationSkipReason(*candidate)
	return true
}

var rotationGatewayPath = regexp.MustCompile(`^(?:/[A-Za-z0-9_.-]+)+/?$`)

func rotationSafeEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Fragment != "" ||
		u.Host != u.Hostname() || verifyHostKey(u.Host) != u.Host || !verificationGatewayHost(u.Host) || !rotationGatewayPath.MatchString(u.EscapedPath()) {
		return false
	}
	for part := range strings.SplitSeq(u.Path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func rotationDerivedEndpoint(endpoint string) bool {
	return catalogProofEndpoint.MatchString(endpoint) && rotationSafeEndpoint(endpoint)
}

func rotationLocalDiagnosticCount(path string) int {
	if _, batchDir := catalogAssertionLayout(path); batchDir == "" {
		return 0
	}
	// Only a bounded projection and unambiguous identities can enumerate skipped
	// positions. They do not confer authority or enter a v1 report or receipt.
	reg, projection, err := loadRotationProjection(path)
	if err != nil {
		return 0
	}
	candidates, _, err := datago.VerificationCandidates(reg, "", "", 0)
	if err != nil || len(candidates) > 2048 {
		return 0
	}
	return len(projection)
}
