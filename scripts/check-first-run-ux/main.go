// Command check-first-run-ux runs deterministic, offline, human-mode first-run
// UX checks against built datapan and dp binaries in a clean temporary folder
// with API key environment variables stripped.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	maxRootHelpLines = 40
	expectedAuthExit = 3
)

type cmdResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

type checkOutcome struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

type report struct {
	OK     bool           `json:"ok"`
	Passed int            `json:"passed"`
	Total  int            `json:"total"`
	Checks []checkOutcome `json:"checks"`
}

func normalizeLF(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func countLines(s string) int {
	trimmed := strings.TrimRight(normalizeLF(s), "\n")
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

func validateRootHelp(r cmdResult) error {
	if r.ExitCode != 0 {
		return fmt.Errorf("exit=%d, want 0 (stderr=%s)", r.ExitCode, strings.TrimSpace(r.Stderr))
	}
	if strings.TrimSpace(r.Stderr) != "" {
		return fmt.Errorf("expected empty stderr, got %q", strings.TrimSpace(r.Stderr))
	}
	out := normalizeLF(r.Stdout)
	if lines := countLines(out); lines > maxRootHelpLines {
		return fmt.Errorf("root help has %d lines, max allowed is %d", lines, maxRootHelpLines)
	}
	for _, want := range []string{
		"Quickstart:",
		"Core commands:",
		"datapan help all",
		"Links:",
		"https://datapan.statpan.com/install",
		"https://datapan.statpan.com/datasets",
		"https://status.statpan.com/datapan",
	} {
		if !strings.Contains(out, want) {
			return fmt.Errorf("root help missing %q", want)
		}
	}
	for _, forbidden := range []string{
		"catalog release verify",
		"health observe",
		"codegen go",
	} {
		if strings.Contains(out, forbidden) {
			return fmt.Errorf("root help leaked admin command %q", forbidden)
		}
	}
	return nil
}

func validateHelpAll(r cmdResult) error {
	if r.ExitCode != 0 {
		return fmt.Errorf("exit=%d, want 0 (stderr=%s)", r.ExitCode, strings.TrimSpace(r.Stderr))
	}
	if strings.TrimSpace(r.Stderr) != "" {
		return fmt.Errorf("expected empty stderr, got %q", strings.TrimSpace(r.Stderr))
	}
	out := normalizeLF(r.Stdout)
	for _, want := range []string{
		"catalog release verify",
		"health observe",
		"datapan codegen go",
	} {
		if !strings.Contains(out, want) {
			return fmt.Errorf("help all missing %q", want)
		}
	}
	return nil
}

func validatePreInitSearchNote(r cmdResult) error {
	if r.ExitCode != 0 {
		return fmt.Errorf("exit=%d, want 0 (stderr=%s)", r.ExitCode, strings.TrimSpace(r.Stderr))
	}
	const want = "built-in sample catalog only; run 'datapan init'"
	if !strings.Contains(normalizeLF(r.Stdout), want) {
		return fmt.Errorf("pre-init search missing %q", want)
	}
	return nil
}

func validateKeyFreeDryRun(r cmdResult) error {
	if r.ExitCode != 0 {
		return fmt.Errorf("exit=%d, want 0 (stderr=%s)", r.ExitCode, strings.TrimSpace(r.Stderr))
	}
	out := normalizeLF(r.Stdout)
	for _, want := range []string{
		"GET ",
		"serviceKey=REDACTED",
		"API key not set yet",
		"datapan access 15126469",
	} {
		if !strings.Contains(out, want) {
			return fmt.Errorf("key-free dry-run missing %q", want)
		}
	}
	return nil
}

func validateKeyFreeLiveBlocked(r cmdResult) error {
	if r.ExitCode != expectedAuthExit {
		return fmt.Errorf("exit=%d, want %d (fail-closed auth gate)", r.ExitCode, expectedAuthExit)
	}
	return nil
}

func validateTryNoDuplicates(r cmdResult) error {
	if r.ExitCode != 0 {
		return fmt.Errorf("exit=%d, want 0 (stderr=%s)", r.ExitCode, strings.TrimSpace(r.Stderr))
	}
	out := normalizeLF(r.Stdout)
	if !strings.Contains(out, "  next:\n") {
		return fmt.Errorf("try output missing %q section", "next:")
	}
	if !strings.Contains(out, "  export commands:\n") {
		return fmt.Errorf("try output missing %q section", "export commands:")
	}
	seen := map[string]int{}
	inCommands := false
	for _, line := range strings.Split(out, "\n") {
		if line == "  next:" || line == "  export commands:" {
			inCommands = true
			continue
		}
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "    ") {
			inCommands = false
			continue
		}
		if !inCommands || !strings.HasPrefix(line, "    ") {
			continue
		}
		parts := strings.SplitN(strings.TrimSpace(line), ":", 2)
		if len(parts) != 2 {
			continue
		}
		cmd := strings.TrimSpace(parts[1])
		seen[cmd]++
		if seen[cmd] > 1 {
			return fmt.Errorf("duplicate command in try output: %q", cmd)
		}
	}
	return nil
}

func validateAccessNeutralPurpose(r cmdResult) error {
	if r.ExitCode != 0 {
		return fmt.Errorf("exit=%d, want 0 (stderr=%s)", r.ExitCode, strings.TrimSpace(r.Stderr))
	}
	out := normalizeLF(r.Stdout)
	if !strings.Contains(out, "본인의 실제 이용 목적과 인증키 보관 방식을 직접 작성하세요.") {
		return fmt.Errorf("access missing manual purpose guidance")
	}
	for _, forbidden := range []string{
		"[프로젝트/서비스명]",
		"StatPan Datapan",
		"source-of-record",
		"runtime secret",
	} {
		if strings.Contains(out, forbidden) {
			return fmt.Errorf("access output contains internal term %q", forbidden)
		}
	}
	return nil
}

func validateVersionParity(datapanRes, dpRes cmdResult) error {
	extract := func(name string, r cmdResult) (string, error) {
		if r.ExitCode != 0 {
			return "", fmt.Errorf("%s version exit=%d, want 0 (stderr=%s)", name, r.ExitCode, strings.TrimSpace(r.Stderr))
		}
		var payload struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal([]byte(r.Stdout), &payload); err != nil {
			return "", fmt.Errorf("%s version invalid JSON: %w", name, err)
		}
		v := strings.TrimSpace(payload.Version)
		if v == "" {
			return "", fmt.Errorf("%s version is empty", name)
		}
		return v, nil
	}
	v1, err := extract("datapan", datapanRes)
	if err != nil {
		return err
	}
	v2, err := extract("dp", dpRes)
	if err != nil {
		return err
	}
	if v1 != v2 {
		return fmt.Errorf("version mismatch: datapan=%q dp=%q", v1, v2)
	}
	return nil
}

func sanitizedEnv() []string {
	stripped := map[string]bool{
		"DATAPAN_DATA_GO_KR_KEY": true,
		"DATA_PORTAL_API_KEY":    true,
		"DATA_GO_KR_SERVICE_KEY": true,
		"DATAPAN_REGISTRY_PATH":  true,
	}
	var env []string
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if stripped[name] {
			continue
		}
		env = append(env, kv)
	}
	return env
}

func runBinary(bin, workDir string, env []string, args ...string) cmdResult {
	cmd := exec.Command(bin, args...)
	cmd.Dir = workDir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return cmdResult{ExitCode: -1, Stderr: err.Error()}
		}
	}
	return cmdResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
	}
}

func runChecks(datapanBin, dpBin, workDir string, env []string) report {
	type checkSpec struct {
		name string
		fn   func() error
	}
	specs := []checkSpec{
		{"root_help", func() error {
			return validateRootHelp(runBinary(datapanBin, workDir, env, "--help"))
		}},
		{"help_all", func() error {
			return validateHelpAll(runBinary(datapanBin, workDir, env, "help", "all"))
		}},
		{"pre_init_search_match", func() error {
			return validatePreInitSearchNote(runBinary(datapanBin, workDir, env, "search", "실거래", "--limit", "1"))
		}},
		{"pre_init_search_empty", func() error {
			return validatePreInitSearchNote(runBinary(datapanBin, workDir, env, "search", "존재하지않는키워드xyz"))
		}},
		{"key_free_dry_run", func() error {
			return validateKeyFreeDryRun(runBinary(datapanBin, workDir, env, "get", "15126469", "--operation", "getRTMSDataSvcAptTrade", "DEAL_YMD=202501", "LAWD_CD=11110", "--dry-run"))
		}},
		{"key_free_live_blocked", func() error {
			return validateKeyFreeLiveBlocked(runBinary(datapanBin, workDir, env, "get", "15126469", "--operation", "getRTMSDataSvcAptTrade", "DEAL_YMD=202501", "LAWD_CD=11110"))
		}},
		{"try_no_duplicates", func() error {
			return validateTryNoDuplicates(runBinary(datapanBin, workDir, env, "try", "아파트", "DEAL_YMD=202501", "LAWD_CD=11110"))
		}},
		{"access_neutral_purpose", func() error {
			return validateAccessNeutralPurpose(runBinary(datapanBin, workDir, env, "access", "15126469"))
		}},
		{"version_parity", func() error {
			return validateVersionParity(
				runBinary(datapanBin, workDir, env, "version", "--json"),
				runBinary(dpBin, workDir, env, "version", "--json"),
			)
		}},
	}

	out := report{OK: true, Total: len(specs), Checks: make([]checkOutcome, 0, len(specs))}
	for _, spec := range specs {
		err := spec.fn()
		if err != nil {
			out.OK = false
			out.Checks = append(out.Checks, checkOutcome{Name: spec.name, OK: false, Detail: err.Error()})
			continue
		}
		out.Passed++
		out.Checks = append(out.Checks, checkOutcome{Name: spec.name, OK: true})
	}
	return out
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintf(os.Stderr, "usage: go run ./scripts/check-first-run-ux <datapan-bin> <dp-bin>\n")
		os.Exit(2)
	}
	datapanBin, err := filepath.Abs(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve datapan binary: %v\n", err)
		os.Exit(2)
	}
	dpBin, err := filepath.Abs(os.Args[2])
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve dp binary: %v\n", err)
		os.Exit(2)
	}
	workDir, err := os.MkdirTemp("", "datapan-first-run-ux-gate-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(2)
	}
	defer os.RemoveAll(workDir)

	rep := runChecks(datapanBin, dpBin, workDir, sanitizedEnv())
	encoded, err := json.Marshal(rep)
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode report: %v\n", err)
		os.Exit(2)
	}
	fmt.Println(string(encoded))
	if !rep.OK {
		for _, c := range rep.Checks {
			if !c.OK {
				fmt.Fprintf(os.Stderr, "FAIL %s: %s\n", c.Name, c.Detail)
			}
		}
		os.Exit(1)
	}
}
