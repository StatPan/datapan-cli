package cli

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/StatPan/datapan-cli/internal/datago"
)

// syncNotUpdated carries one sync whose response did not become a table.
type syncNotUpdated struct {
	OutputDir    string
	GeneratedAt  string
	KeyName      string
	Plan         requestPlan
	Envelope     datago.ResponseEnvelope
	Trust        registryTrustContext
	Verification operationVerificationContext
	Failure      *executionFailure
	Recovered    string
	// CountMismatch marks rows that contradict the response's total count.
	CountMismatch bool
}

// syncTableReason names why a response cannot become a table. It describes
// the response only; it never claims a network cause.
func syncTableReason(envelope datago.ResponseEnvelope) (string, string) {
	if !envelope.OK {
		return "response_not_ok", fmt.Sprintf("응답이 정상이 아닙니다(%s, HTTP %d)", envelope.SemanticStatus, envelope.StatusCode)
	}
	body := bytes.TrimSpace([]byte(envelope.Body))
	switch {
	case len(body) == 0:
		return "empty_response", "빈 응답이라 표를 만들 수 없습니다"
	case body[0] == '<':
		if !xmlComplete(body) {
			return "incomplete_xml", "XML 응답이 끝까지 온전하지 않습니다"
		}
		return "xml_not_tabular", "XML 응답은 아직 표로 바꾸지 못합니다"
	case body[0] == '{' || body[0] == '[':
		if !json.Valid(body) {
			return "incomplete_json", "JSON 응답이 끝까지 온전하지 않습니다"
		}
		return "rows_not_found", "JSON 응답에서 표로 만들 행을 찾지 못했습니다"
	default:
		return "not_tabular", "표로 바꿀 수 있는 JSON 응답이 아닙니다(CSV·일반 텍스트 등)"
	}
}

// xmlComplete reports whether the document reads to its end with every
// element closed. Unknown entities and declared encodings are not treated as
// truncation.
func xmlComplete(body []byte) bool {
	decoder := xml.NewDecoder(bytes.NewReader(body))
	decoder.Strict = false
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	depth, elements := 0, 0
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return depth == 0 && elements > 0
		}
		if err != nil {
			return false
		}
		switch token.(type) {
		case xml.StartElement:
			depth++
			elements++
		case xml.EndElement:
			depth--
		}
	}
}

func (a app) syncTableNotUpdated(jsonOut bool, n syncNotUpdated) int {
	reason, message := syncTableReason(n.Envelope)
	if n.CountMismatch {
		reason, message = "count_mismatch", "응답의 총건수와 행 수가 맞지 않습니다"
	}
	previous := syncPreviousTable(n.OutputDir)
	code := exitTableNotUpdated
	if !n.Envelope.OK {
		code = exitRequest
	}
	receivedDir, files, receivedErr := writeSyncReceived(n, reason, previous)
	payload := map[string]any{
		"ok":               false,
		"error":            "sync_table_not_updated",
		"reason":           reason,
		"message":          message,
		"previous_table":   previous,
		"cache_dir":        n.OutputDir,
		"received_dir":     receivedDir,
		"redaction_count":  n.Envelope.Redactions,
		"dataset":          n.Plan.Spec.ID,
		"title":            n.Plan.Spec.Title,
		"operation":        n.Plan.Operation.Name,
		"provider":         n.Envelope.Provider,
		"status_code":      n.Envelope.StatusCode,
		"semantic_status":  n.Envelope.SemanticStatus,
		"provider_message": n.Envelope.Message,
		"rows":             0,
		"registry_trust":   n.Trust,
		"verification":     n.Verification,
		"files":            files,
		"next_steps":       syncNotUpdatedNextSteps(previous, receivedDir),
	}
	if receivedErr != nil {
		payload["received_error"] = receivedErr.Error()
	}
	if n.Failure != nil {
		payload["failure"] = *n.Failure
	}
	if n.Recovered != "" {
		payload["recovered_from"] = n.Recovered
	}
	if warning := verificationEvidenceWarning(n.Verification); warning != nil {
		payload["evidence_warning"] = warning
	}
	if jsonOut {
		if c := a.writeJSON(payload); c != exitOK {
			return c
		}
		return code
	}
	printRegistryTrustBrief(a.stderr, n.Trust)
	printVerificationBrief(a.stderr, n.Verification)
	printRedactions(a.stderr, n.Envelope.Redactions)
	fmt.Fprintf(a.stderr, "sync: 새 표를 만들지 못했습니다: %s\n", message)
	printSyncPreviousTable(a.stderr, n.OutputDir)
	if receivedDir != "" {
		fmt.Fprintf(a.stderr, "  받은 원문: %s\n", filepath.Join(receivedDir, "response.json"))
	} else if receivedErr != nil {
		fmt.Fprintf(a.stderr, "  받은 원문을 저장하지 못했습니다: %v\n", receivedErr)
	}
	if n.Failure != nil {
		printExecutionFailureBrief(a.stderr, *n.Failure)
	}
	if code == exitTableNotUpdated {
		fmt.Fprintf(a.stderr, "  종료 코드 %d: 표가 바뀌지 않았습니다.\n", code)
	}
	return code
}

// syncPreviousTable reports whether a table folder exists to be kept.
func syncPreviousTable(dir string) string {
	if info, err := os.Lstat(dir); err == nil && info.IsDir() {
		return "kept"
	}
	return "none"
}

func printSyncPreviousTable(w io.Writer, dir string) {
	if syncPreviousTable(dir) == "kept" {
		fmt.Fprintf(w, "  이전 표를 그대로 두었습니다: %s\n", dir)
	} else {
		fmt.Fprintf(w, "  이전 정상본이 없습니다. 표 폴더를 만들지 않았습니다: %s\n", dir)
	}
}

func syncNotUpdatedNextSteps(previous, receivedDir string) []string {
	steps := []string{}
	if previous == "kept" {
		steps = append(steps, "keep using the previous table; it was not changed")
	}
	if receivedDir != "" {
		steps = append(steps, "inspect the received response: "+filepath.Join(receivedDir, "response.json"))
	}
	return append(steps, "retry sync after the provider returns a JSON response with rows")
}

// writeSyncReceived stores the response next to, never inside, the table
// folder: <dir>.received/<UTC time>-<random>/. The record is staged and
// renamed so it appears whole or not at all.
func writeSyncReceived(n syncNotUpdated, reason, previous string) (string, []syncCacheFile, error) {
	clean := filepath.Clean(n.OutputDir)
	root := clean + ".received"
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, fmt.Errorf("create received folder: %w", err)
	}
	dir := filepath.Join(root, time.Now().UTC().Format("20060102T150405Z")+"-"+strings.ToLower(rand.Text()[:8]))
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return "", nil, fmt.Errorf("received folder name unavailable: %s", dir)
	}
	extra := map[string]any{"table": "not_built", "reason": reason, "previous_table": previous, "table_dir": n.OutputDir}
	built, err := buildSyncCache(dir, n.GeneratedAt, version, n.KeyName, n.Plan, n.Envelope, n.Trust, n.Verification, false, extra)
	if err != nil {
		return "", nil, err
	}
	staged, err := stageSyncDirectory(dir, built.Generated)
	if err != nil {
		return "", nil, err
	}
	if err := registryInstallRename(staged.Staged, dir); err != nil {
		_ = os.RemoveAll(staged.Staged)
		return "", nil, fmt.Errorf("store received response: %w", err)
	}
	syncParentDirectory(dir)
	return dir, built.Files, nil
}

// stageSyncDirectory writes a flat set into a hidden sibling, flushes each
// file, then reads the set back and compares it with what was intended.
func stageSyncDirectory(target string, files map[string][]byte) (registryInstallTarget, error) {
	parent := filepath.Dir(filepath.Clean(target))
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return registryInstallTarget{}, err
	}
	staged, err := os.MkdirTemp(parent, "."+filepath.Base(target)+".stage-*")
	if err != nil {
		return registryInstallTarget{}, err
	}
	fail := func(err error) (registryInstallTarget, error) {
		_ = os.RemoveAll(staged)
		return registryInstallTarget{}, err
	}
	names := make([]string, 0, len(files))
	for name := range files {
		if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
			return fail(fmt.Errorf("invalid sync file name: %q", name))
		}
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		f, err := os.OpenFile(filepath.Join(staged, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return fail(err)
		}
		_, werr := f.Write(files[name])
		serr := f.Sync()
		cerr := f.Close()
		if err := errors.Join(werr, serr, cerr); err != nil {
			return fail(err)
		}
	}
	entries, err := os.ReadDir(staged)
	if err != nil {
		return fail(err)
	}
	if len(entries) != len(names) {
		return fail(fmt.Errorf("staged sync set has %d files, want %d", len(entries), len(names)))
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(staged, name))
		if err != nil {
			return fail(err)
		}
		if !bytes.Equal(data, files[name]) {
			return fail(fmt.Errorf("staged sync file differs after write: %s", name))
		}
	}
	syncParentDirectory(filepath.Join(staged, names[0]))
	return registryInstallTarget{Target: target, Staged: staged}, nil
}

// syncRecoveryError lists backups when more than one could be the previous set.
type syncRecoveryError struct {
	Target  string
	Backups []string
}

func (e *syncRecoveryError) Error() string {
	return fmt.Sprintf("%s is missing and %d interrupted-update backups exist: %s", e.Target, len(e.Backups), strings.Join(e.Backups, ", "))
}

// recoverSyncCacheDirectory restores the set that an interrupted commit left
// in its hidden backup. It acts only when the table folder is missing and
// exactly one backup exists; it never picks between several.
func recoverSyncCacheDirectory(outputDir string) (string, error) {
	clean := filepath.Clean(outputDir)
	if _, err := os.Lstat(clean); err == nil {
		return "", nil
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect sync cache: %w", err)
	}
	parent := filepath.Dir(clean)
	entries, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("inspect sync cache parent: %w", err)
	}
	prefix := "." + filepath.Base(clean) + ".backup-v1-"
	var backups []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			backups = append(backups, filepath.Join(parent, e.Name()))
		}
	}
	switch len(backups) {
	case 0:
		return "", nil
	case 1:
		if err := registryInstallRename(backups[0], clean); err != nil {
			return "", fmt.Errorf("restore interrupted sync cache: %w", err)
		}
		syncParentDirectory(clean)
		return backups[0], nil
	default:
		return "", &syncRecoveryError{Target: clean, Backups: backups}
	}
}

func (a app) failSyncRecovery(jsonOut bool, outputDir string, plan requestPlan, trust registryTrustContext, verification operationVerificationContext, err error) int {
	var backups []string
	var recovery *syncRecoveryError
	if errors.As(err, &recovery) {
		backups = recovery.Backups
	}
	if jsonOut {
		if code := a.writeJSON(map[string]any{
			"ok": false, "error": "sync_cache_recovery_failed", "message": err.Error(),
			"cache_dir": outputDir, "backups": backups, "dataset": plan.Spec.ID, "operation": plan.Operation.Name,
			"registry_trust": trust, "verification": verification,
			"next_steps": []string{"move the backup to keep to the table folder name, then retry sync", "nothing was sent"},
		}); code != exitOK {
			return code
		}
		return exitRequest
	}
	return a.fail(exitRequest, "이전 표를 되살릴 수 없어 보내지 않았습니다: %v", err)
}

// jsonTotals collects every totalCount in a JSON body. It returns nil when
// the body is not JSON.
func jsonTotals(body string) []int {
	var payload any
	if json.Unmarshal([]byte(body), &payload) != nil {
		return nil
	}
	var totals []int
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, child := range t {
				if k == "totalCount" || k == "total_count" {
					if n, ok := syncIntValue(child); ok {
						totals = append(totals, n)
						continue
					}
				}
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		}
	}
	walk(payload)
	return totals
}

func syncIntValue(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		if t == float64(int(t)) {
			return int(t), true
		}
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(t), "%d", &n); err == nil && fmt.Sprint(n) == strings.TrimSpace(t) {
			return n, true
		}
	}
	return 0, false
}

// syncCountMismatch reports rows that contradict the total count: no rows
// while the total is above zero, or rows while every total is zero.
func syncCountMismatch(envelope datago.ResponseEnvelope, rows int) bool {
	totals := jsonTotals(envelope.Body)
	if len(totals) == 0 {
		return false
	}
	allZero := true
	for _, n := range totals {
		if n != 0 {
			allZero = false
		}
		if rows == 0 && n > 0 {
			return true
		}
	}
	return rows > 0 && allZero
}

// syncConfirmedZero accepts a response without a row slot as an empty table
// only when all four hold: the JSON is complete, every provider result code
// is the normal one, every total count is 0, and nothing in it could be a row.
func syncConfirmedZero(envelope datago.ResponseEnvelope) bool {
	if !envelope.OK || envelope.ProviderStatus == nil || !envelope.ProviderStatus.OK {
		return false
	}
	var payload any
	if json.Unmarshal([]byte(envelope.Body), &payload) != nil {
		return false
	}
	totals := jsonTotals(envelope.Body)
	if len(totals) == 0 {
		return false
	}
	for _, n := range totals {
		if n != 0 {
			return false
		}
	}
	codes, rowLike := 0, false
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch t := v.(type) {
		case map[string]any:
			if (key == "items" || key == "item") && len(t) > 0 {
				for k, child := range t {
					if k != "item" || !syncEmptyValue(child) {
						rowLike = true
					}
				}
			}
			for k, child := range t {
				// Only the envelope may nest objects; any other object could be a row.
				if m, ok := child.(map[string]any); ok && len(m) > 0 && k != "response" && k != "header" && k != "body" && k != "items" {
					rowLike = true
				}
				if k == "resultCode" {
					codes++
					code := ""
					switch c := child.(type) {
					case string:
						code = strings.TrimSpace(c)
					case float64:
						code = fmt.Sprintf("%.0f", c)
					}
					if code != envelope.ProviderStatus.Code {
						rowLike = true
					}
				}
				walk(k, child)
			}
		case []any:
			if len(t) > 0 {
				rowLike = true
			}
		case string:
			if (key == "items" || key == "item") && strings.TrimSpace(t) != "" {
				rowLike = true
			}
		}
	}
	walk("", payload)
	return codes > 0 && !rowLike
}

func syncEmptyValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}
