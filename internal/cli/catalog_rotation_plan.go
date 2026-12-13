package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	rotationPlanVersion    = "datapan.rotation-input-plan.v1"
	rotationReceiptVersion = "datapan.rotation-input-receipt.v1"
	rotationDigestEnv      = "DATAPAN_ROTATION_PLAN_DIGEST"
	rotationBatchDigestEnv = "DATAPAN_ROTATION_BATCH_SHA256"
	rotationPlanMaxBytes   = 1 << 20
	rotationDerived        = "derived"
	rotationLegacy         = "legacy"
)

var (
	errRotationProofMissing = errors.New("rotation_input_proof_missing")
	errRotationProofInvalid = errors.New("rotation_input_proof_invalid")
	errRotationContext      = errors.New("rotation_context_mismatch")
	errRotationBinding      = errors.New("rotation_shard_binding_invalid")
)

type rotationContext struct {
	RunID           string `json:"run_id"`
	RunAttempt      string `json:"run_attempt"`
	ShardIndex      int    `json:"shard_index"`
	RegistryMainSHA string `json:"registry_main_sha"`
}

type rotationOperation struct {
	ID           string
	Kind         string
	Params       map[string]string
	EvidenceRefs []string
}

type rotationPlan struct {
	Context    rotationContext
	Digest     string
	BatchSHA   string
	Operations []rotationOperation
}

// Authentication is supplied by the trusted runner, not by the local sidecar.
// Registry #1006 owns evidence validation, age, and policy; the independently
// supplied digest authenticates that issuer's decision for this exact context.
func loadRotationPlan(path string, env Env) (rotationPlan, error) {
	lookup := func(name string) string { value, _ := env.LookupEnv(name); return value }
	digest, batchSHA := lookup(rotationDigestEnv), lookup(rotationBatchDigestEnv)
	run, attempt, index, sha := lookup("GITHUB_RUN_ID"), lookup("GITHUB_RUN_ATTEMPT"), lookup("SHARD_INDEX"), lookup("GITHUB_SHA")
	if digest == "" || batchSHA == "" || run == "" || attempt == "" || index == "" || sha == "" {
		return rotationPlan{}, errRotationProofMissing
	}
	if !validSHA256Digest(digest) || !validSHA256Digest(batchSHA) {
		return rotationPlan{}, errRotationProofInvalid
	}
	shard, err := parseRotationShard(index)
	if err != nil || !rotationPositiveDecimal(run) || !rotationPositiveDecimal(attempt) || !validGitCommitRevision(sha) {
		return rotationPlan{}, errRotationContext
	}
	data, err := readRotationFile(path, rotationPlanMaxBytes)
	if errors.Is(err, os.ErrNotExist) {
		return rotationPlan{}, errRotationProofMissing
	}
	if err != nil {
		return rotationPlan{}, errRotationProofInvalid
	}
	plan, err := decodeRotationPlan(data, digest)
	if err != nil {
		return rotationPlan{}, err
	}
	if plan.Context != (rotationContext{RunID: run, RunAttempt: attempt, ShardIndex: shard, RegistryMainSHA: sha}) {
		return rotationPlan{}, errRotationContext
	}
	plan.BatchSHA = batchSHA
	return plan, nil
}

func readRotationFile(path string, maxBytes int64) ([]byte, error) {
	if info, err := os.Stat(path); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, errRotationProofInvalid
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, errRotationProofInvalid
	}
	return data, nil
}

func rotationPositiveDecimal(value string) bool {
	return catalogDecimal(value) && value[0] != '0'
}

func parseRotationShard(value string) (int, error) {
	n, err := strconv.ParseUint(value, 10, 31)
	if err != nil || strconv.FormatUint(n, 10) != value {
		return 0, errRotationContext
	}
	return int(n), nil
}

func decodeRotationPlan(data []byte, expected string) (rotationPlan, error) {
	if !rotationStrictJSON(data, 128_000) {
		return rotationPlan{}, errRotationProofInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var wire map[string]any
	if dec.Decode(&wire) != nil || len(wire) != 4 || wire["schema_version"] != rotationPlanVersion {
		return rotationPlan{}, errRotationProofInvalid
	}
	digest, _ := wire["plan_digest"].(string)
	if !validSHA256Digest(expected) || digest != expected {
		return rotationPlan{}, errRotationProofInvalid
	}
	delete(wire, "plan_digest")
	if catalogScopeSHA(catalogScopeJSON(wire)) != digest {
		return rotationPlan{}, errRotationProofInvalid
	}
	context, _ := wire["context"].(map[string]any)
	run, _ := context["run_id"].(string)
	attempt, _ := context["run_attempt"].(string)
	index, _ := context["shard_index"].(json.Number)
	sha, _ := context["registry_main_sha"].(string)
	shard, err := parseRotationShard(string(index))
	ops, _ := wire["operations"].([]any)
	if len(context) != 4 || !rotationPositiveDecimal(run) || !rotationPositiveDecimal(attempt) || !validGitCommitRevision(sha) || err != nil || len(ops) == 0 {
		return rotationPlan{}, errRotationProofInvalid
	}
	plan := rotationPlan{Context: rotationContext{run, attempt, shard, sha}, Digest: digest, Operations: make([]rotationOperation, 0, len(ops))}
	seen := make(map[string]bool, len(ops))
	for _, value := range ops {
		row, _ := value.(map[string]any)
		id, _ := row["op_id"].(string)
		kind, _ := row["binding_kind"].(string)
		params, _ := row["default_params"].(map[string]any)
		refs, _ := row["evidence_refs"].([]any)
		if len(row) != 4 || !validSHA256Digest(id) || seen[id] || params == nil || refs == nil {
			return rotationPlan{}, errRotationProofInvalid
		}
		seen[id] = true
		switch kind {
		case rotationLegacy:
			if len(params) != 0 || len(refs) != 0 {
				return rotationPlan{}, errRotationProofInvalid
			}
		case rotationDerived:
			if len(params) == 0 || len(refs) < 2 { // A proof digest and independent evidence.
				return rotationPlan{}, errRotationProofInvalid
			}
		default:
			return rotationPlan{}, errRotationProofInvalid
		}
		op := rotationOperation{ID: id, Kind: kind, Params: make(map[string]string, len(params)), EvidenceRefs: make([]string, 0, len(refs))}
		for name, value := range params {
			str, ok := value.(string)
			if !ok || name == "" || strings.TrimSpace(str) == "" {
				return rotationPlan{}, errRotationProofInvalid
			}
			op.Params[name] = str
		}
		for _, value := range refs {
			ref, _ := value.(string)
			if !validSHA256Digest(ref) {
				return rotationPlan{}, errRotationProofInvalid
			}
			op.EvidenceRefs = append(op.EvidenceRefs, ref)
		}
		if !slices.IsSorted(op.EvidenceRefs) || len(slices.Compact(slices.Clone(op.EvidenceRefs))) != len(op.EvidenceRefs) {
			return rotationPlan{}, errRotationProofInvalid
		}
		plan.Operations = append(plan.Operations, op)
	}
	return plan, nil
}

// encoding/json replaces unpaired UTF-16 surrogate escapes with U+FFFD. Reject
// those bytes before decoding so a malformed plan cannot share a valid digest.
func rotationPairedSurrogates(data []byte) bool {
	for i := 0; i+1 < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		i++
		if data[i] != 'u' || i+4 >= len(data) {
			continue // JSON syntax is checked separately.
		}
		n, _ := strconv.ParseUint(string(data[i+1:i+5]), 16, 16)
		switch {
		case n >= 0xDC00 && n <= 0xDFFF:
			return false
		case n >= 0xD800 && n <= 0xDBFF:
			if i+10 >= len(data) || data[i+5] != '\\' || data[i+6] != 'u' {
				return false
			}
			low, _ := strconv.ParseUint(string(data[i+7:i+11]), 16, 16)
			if low < 0xDC00 || low > 0xDFFF {
				return false
			}
			i += 6
		}
		i += 4
	}
	return true
}

func rotationStrictJSON(data []byte, tokens int) bool {
	return utf8.Valid(data) && rotationPairedSurrogates(data) && preflightHealthJSONWithLimits(data, tokens, 0, true) == nil
}
