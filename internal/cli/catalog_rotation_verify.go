package cli

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/StatPan/datapan-cli/internal/datago"
)

const (
	rotationTransportUnsupported = "rotation_transport_unsupported"
	rotationApprovalUnproven     = "rotation_approval_unproven"
	rotationPlanFlag             = "--rotation-plan"
	rotationReceiptFlag          = "--rotation-receipt"
	rotationRequestMismatch      = "rotation_final_request_mismatch"
	rotationOptionsInvalid       = "rotation_options_invalid"
)

type rotationInvocation struct {
	Registry, Plan, Report, Receipt string
	Limit                           int
	Timeout                         time.Duration
}

// Intercept rotation before dotenv loading, install recovery, implicit Registry
// discovery or any legacy verification path. Only process environment inputs
// supplied independently by the trusted runner may authenticate the plan.
func rotationVerifyRequested(args []string, env Env) bool {
	if len(args) == 0 || args[0] != "verify" && (len(args) < 2 || args[0] != "catalog" || args[1] != "verify") {
		return false
	}
	_, hasDigest := env.LookupEnv(rotationDigestEnv)
	_, hasBatchDigest := env.LookupEnv(rotationBatchDigestEnv)
	return hasDigest || hasBatchDigest || hasAnyArg(args, rotationPlanFlag, rotationReceiptFlag)
}

func parseRotationInvocation(args []string) (rotationInvocation, error) {
	out := rotationInvocation{Timeout: defaultCallTimeout}
	seen := map[string]bool{}
	for len(args) > 0 {
		flag, value, inline := strings.Cut(args[0], "=")
		args = args[1:]
		if seen[flag] {
			return out, errors.New(rotationOptionsInvalid)
		}
		seen[flag] = true
		if !inline {
			if len(args) == 0 || strings.HasPrefix(args[0], "--") {
				return out, errors.New(rotationOptionsInvalid)
			}
			value, args = args[0], args[1:]
		}
		if strings.TrimSpace(value) == "" || value == "-" {
			return out, errors.New(rotationOptionsInvalid)
		}
		switch flag {
		case "--registry":
			out.Registry = value
		case rotationPlanFlag:
			out.Plan = value
		case "--output":
			out.Report = value
		case rotationReceiptFlag:
			out.Receipt = value
		case "--limit":
			limit, err := parseRotationShard(value)
			if err != nil {
				return out, errors.New(rotationOptionsInvalid)
			}
			out.Limit = limit
		case "--timeout":
			if catalogDecimal(value) {
				value += "s"
			}
			timeout, err := time.ParseDuration(value)
			if err != nil || timeout <= 0 {
				return out, errors.New(rotationOptionsInvalid)
			}
			out.Timeout = timeout
		default:
			return out, errors.New(rotationOptionsInvalid)
		}
	}
	if out.Plan == "" || out.Receipt == "" || out.Registry == "" || out.Report == "" {
		return out, errRotationProofMissing
	}
	return out, nil
}

func (a app) catalogRotationVerify(args []string, jsonOut bool) int {
	options, err := parseRotationInvocation(args)
	if errors.Is(err, errRotationProofMissing) {
		return a.rotationProofRejected(jsonOut, options.Registry, err)
	}
	if err != nil {
		return a.rotationRejected(jsonOut, exitUsage, err.Error())
	}
	issued, err := loadRotationPlan(options.Plan, a.env)
	if err != nil {
		return a.rotationProofRejected(jsonOut, options.Registry, err)
	}
	reportPath, receiptPath, err := rotationOutputPaths(options.Registry, options.Report, options.Receipt)
	if errors.Is(err, errRotationBinding) {
		return a.rotationRejected(jsonOut, exitUsage, errRotationBinding.Error())
	}
	if err != nil {
		return a.rotationRejected(jsonOut, exitUsage, "rotation_output_unavailable")
	}
	reg, projection, err := loadRotationProjection(options.Registry)
	if err != nil {
		return a.rotationRejected(jsonOut, exitUsage, errRotationBinding.Error())
	}
	candidates, _, err := datago.VerificationCandidates(reg, "", "", 0)
	if err != nil || (options.Limit > 0 && options.Limit < len(candidates)) {
		return a.rotationProofRejected(jsonOut, options.Registry, errRotationBinding)
	}
	assertions := openCatalogAssertionRegistryWithProjection(options.Registry, candidates, projection, issued.BatchSHA)
	defer assertions.close()
	ops, err := bindRotationShard(options.Registry, assertions, issued, candidates)
	if err != nil {
		return a.rotationProofRejected(jsonOut, options.Registry, err)
	}

	report := datago.VerificationReport{
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Provider:      catalogDataGoProvider,
		Limit:         options.Limit,
		Timeout:       options.Timeout.String(),
		FilteredCount: len(candidates),
		Results:       make([]datago.VerificationResult, len(candidates)),
	}
	resolved := make([]bool, len(candidates))
	invalidOverlay := false
	for i := range candidates {
		candidate := &candidates[i]
		_, manifestOperation, _ := assertions.boundOperation(candidate.Spec, candidate.Operation)
		diagnostic, eligible := assertions.requirednessFor(candidate)
		reason := diagnostic.SkipReason
		resolved[i] = diagnostic.ProofSHA256 != ""
		if !rotationSafeEndpoint(candidate.Operation.Endpoint) {
			if reason == "" || reason == "missing_required_params" {
				reason = rotationTransportUnsupported
			}
		} else if ops[i].Kind == rotationDerived {
			if manifestOperation.Protocol != "REST" || manifestOperation.Transport.Method != http.MethodGet ||
				!rotationDerivedEndpoint(candidate.Operation.Endpoint) || !rotationCandidateInputs(candidate, ops[i]) {
				reason, invalidOverlay = rotationParamsRejected, true
			} else if eligible {
				resolved[i] = true
				reason = candidate.SkipReason
				if reason == "missing_required_params" {
					reason = rotationParamsMissing
				}
			}
		}
		if (reason == "" || reason == "missing_required_params" || reason == rotationParamsMissing) && !rotationAutoApproved(candidate.Operation) {
			reason = rotationApprovalUnproven
		}
		if reason == "" && (candidate.DependencyClass != "data_go_kr_gateway" || manifestOperation.Protocol != "REST" || manifestOperation.Transport.Method != http.MethodGet) {
			reason = rotationTransportUnsupported
		}
		report.Results[i] = rotationResult(*candidate, reason)
	}
	if invalidOverlay {
		// An authenticated but inapplicable overlay invalidates the entire
		// dispatch batch. Publish diagnostics only, not a consumable receipt.
		for i := range report.Results {
			if report.Results[i].Reason == "" {
				report.Results[i].Reason = "rotation_batch_preflight_failed"
			}
		}
		return a.rotationOutcome(jsonOut, exitUsage, report, rotationParamsRejected)
	}

	pacer := newVerificationPacer(a.http, liveVerificationClock())
	receipt := rotationReceipt{Schema: rotationReceiptVersion, Context: issued.Context, PlanDigest: issued.Digest, Results: make([]rotationReceiptResult, len(candidates))}
	authMissing, blocked := false, false
	for i, op := range ops {
		row := rotationReceiptResult{ResultIndex: i, OpID: op.ID, BindingKind: op.Kind, EvidenceRefs: op.EvidenceRefs, PlanDigest: issued.Digest}
		result := &report.Results[i]
		if result.Reason == "" {
			row.UsedParamsDigest = a.executeRotationCandidate(pacer, assertions, candidates[i], op, resolved[i], options.Timeout, report.GeneratedAt, result)
			row.Dispatched = row.UsedParamsDigest != ""
		}
		authMissing = authMissing || result.Reason == "missing_auth"
		switch result.Reason {
		case rotationRequestMismatch, rotationParamsMissing, "rotation_request_unavailable", rotationApprovalUnproven, rotationTransportUnsupported,
			"approval_required", catalogRequirednessUnavailable, catalogConditionalRequiredness:
			blocked = true
		}
		receipt.Results[i] = row
	}
	report.Politeness = pacer.report()
	for i := range report.Politeness.Hosts {
		// Retry-After affects pacing, but an upstream echo is not evidence.
		report.Politeness.Hosts[i].RetryAfter = ""
	}
	report.Summary = datago.SummarizeVerification(report.Results)
	if err := writeRotationEvidence(reportPath, receiptPath, report, receipt); err != nil {
		return a.rotationRejected(jsonOut, exitRequest, "rotation_output_write_failed")
	}
	code := verificationExitCode(report.Summary, authMissing)
	if code == exitOK && (blocked || report.Summary.Skipped == report.Summary.Total) {
		code = exitRequest
	}
	return a.rotationOutcome(jsonOut, code, report, "")
}

func rotationResult(candidate datago.VerificationCandidate, reason string) datago.VerificationResult {
	result := datago.NewSkippedVerificationResult(candidate, reason)
	result.Reason = reason // Do not restore a superseded legacy missing-parameter reason.
	result.Params, result.MissingParams = nil, nil
	if reason == rotationParamsMissing || reason == "missing_required_params" {
		result.MissingParams = candidate.MissingParams
	}
	return result
}

func rotationAutoApproved(op datago.Operation) bool {
	return op.Source != nil && op.Source.Raw["is_confirmed_for_dev_nm"] == "자동승인" && op.Source.Raw["is_confirmed_for_prod_nm"] == "자동승인"
}

func (a app) executeRotationCandidate(pacer *verificationPacer, registry *catalogAssertionRegistry, candidate datago.VerificationCandidate, op rotationOperation, resolved bool, timeout time.Duration, generatedAt string, result *datago.VerificationResult) string {
	var inputs *datago.VerificationCandidate
	if resolved {
		inputs = &candidate
	}
	plan, _, err := a.requestPlanWithInputs(candidate.Spec, candidate.Operation, candidate.Params, inputs)
	if err != nil {
		var missing errAuth
		if errors.As(err, &missing) {
			result.Reason = "missing_auth"
		} else {
			result.Reason = "rotation_request_unavailable"
		}
		return ""
	}
	if plan.Adapter != nil {
		result.Reason = rotationTransportUnsupported
		return ""
	}
	plan.Timeout = timeout
	guard := &rotationDispatch{endpoint: candidate.Operation.Endpoint, overlay: op.Params}
	paced := &verificationPacedCandidate{pacer: pacer, beforeDispatch: guard.validate}
	a.http = paced
	started := time.Now()
	assertion := registry.assertionFor(plan)
	envelope, err := a.executeRequest(plan, false, assertion)
	result.DurationMS = time.Since(started).Milliseconds()
	result.VerifiedAt = generatedAt
	switch {
	case guard.mismatch:
		result.Reason = rotationRequestMismatch
	case err != nil:
		result.Reason = "rotation_request_failed"
		if guard.usedDigest != "" {
			result.Status = "failed"
		} else {
			result.Reason = "rotation_request_unavailable"
		}
	case !envelope.OK:
		result.Status, result.Reason = "failed", envelope.SemanticStatus
		if assertion.applies() && envelope.ProviderStatus == nil && envelope.Message != "" {
			result.Reason = envelope.Message // Assertion reasons are fixed CLI codes.
		}
	default:
		result.Status, result.Reason = "verified", ""
	}
	result.SemanticStatus = envelope.SemanticStatus // Fixed classifier label only.
	if envelope.StatusCode >= 100 && envelope.StatusCode <= 599 {
		result.HTTPStatus = envelope.StatusCode
	}
	// Preserve quota and pacing outcomes, without copying provider messages,
	// URL, parameters, or transport errors from the execution envelope.
	row := []datago.VerificationResult{*result}
	paced.finishCandidate(row)
	*result = row[0]
	return guard.usedDigest
}

type rotationDispatch struct {
	endpoint   string
	overlay    map[string]string
	usedDigest string
	mismatch   bool
}

// Called inside the pacing gate, immediately before the real client. A wait,
// quota stop, or rejected final request never gets an actual-used digest.
func (g *rotationDispatch) validate(req *http.Request) error {
	if g.usedDigest == "" && req.URL != nil && req.Method == http.MethodGet && req.Body == nil && req.Host == req.URL.Host &&
		rotationSafeEndpoint(g.endpoint) && rotationSafeEndpoint(req.URL.String()) {
		target, err := url.Parse(g.endpoint)
		actual := *req.URL
		actual.RawQuery, actual.ForceQuery = "", false
		if err == nil {
			target.RawQuery, target.ForceQuery = "", false
			if actual.String() == target.String() {
				if digest := rotationUsedDigest(req.URL.RawQuery, g.overlay); digest != "" {
					g.usedDigest = digest
					return nil
				}
			}
		}
	}
	g.mismatch = true
	return errors.New(rotationRequestMismatch)
}

func rotationUsedDigest(rawQuery string, overlay map[string]string) string {
	params, err := url.ParseQuery(rawQuery)
	if err != nil {
		return ""
	}
	used := make(map[string]string, len(overlay))
	for name, expected := range overlay {
		value, unique := datago.RotationExactQueryValue(params, name)
		if !unique || value != expected {
			return ""
		}
		used[name] = value
	}
	return catalogScopeSHA(catalogScopeJSON(used))
}

// A failed plan does not generate evidence. When the local shard is itself
// recognizable, include value-free diagnostic indices, not untrusted plan rows.
func (a app) rotationProofRejected(jsonOut bool, registry string, reason error) int {
	if jsonOut {
		if count := rotationLocalDiagnosticCount(registry); count > 0 {
			type skip struct {
				Index  int    `json:"result_index"`
				Status string `json:"status"`
				Reason string `json:"reason"`
			}
			skipped := make([]skip, count)
			for i := range skipped {
				skipped[i] = skip{i, "skipped", reason.Error()}
			}
			if code := a.writeJSON(map[string]any{"ok": false, "status": "skipped", "error": reason.Error(), "skipped_results": skipped}); code != exitOK {
				return code
			}
			return exitUsage
		}
	}
	return a.rotationRejected(jsonOut, exitUsage, reason.Error())
}

func (a app) rotationRejected(jsonOut bool, code int, reason string) int {
	if jsonOut {
		if status := a.writeJSON(map[string]any{"ok": false, "status": "skipped", "error": reason}); status != exitOK {
			return status
		}
		return code
	}
	return a.fail(code, "%s", reason)
}

func (a app) rotationOutcome(jsonOut bool, code int, report datago.VerificationReport, reason string) int {
	report.Summary = datago.SummarizeVerification(report.Results)
	if jsonOut {
		if status := a.writeJSON(map[string]any{"ok": code == exitOK, "error": reason, "report": report}); status != exitOK {
			return status
		}
	} else {
		fmt.Fprintf(a.stdout, "Catalog rotation verification: %d verified, %d failed, %d skipped\n", report.Summary.Verified, report.Summary.Failed, report.Summary.Skipped)
		for _, row := range report.Results {
			fmt.Fprintf(a.stdout, "- %s %s %s %s\n", row.Status, row.DatasetID, row.Operation, row.Reason)
		}
	}
	return code
}
