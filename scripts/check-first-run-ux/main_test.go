package main

import (
	"strings"
	"testing"
)

func TestValidateRootHelp(t *testing.T) {
	valid := cmdResult{
		ExitCode: 0,
		Stdout: strings.Join([]string{
			"datapan",
			"Quickstart:",
			"Core commands:",
			"datapan help all",
			"Links:",
			"https://datapan.statpan.com/install?utm_source=datapan_cli",
			"https://datapan.statpan.com/datasets?utm_source=datapan_cli",
			"https://status.statpan.com/datapan?utm_source=datapan_cli",
		}, "\n") + "\n",
	}
	if err := validateRootHelp(valid); err != nil {
		t.Fatalf("expected valid root help, got %v", err)
	}

	t.Run("catches too many lines", func(t *testing.T) {
		r := valid
		r.Stdout += strings.Repeat("extra\n", 40)
		if err := validateRootHelp(r); err == nil {
			t.Fatal("expected error for oversized root help")
		}
	})

	t.Run("catches leaked admin command", func(t *testing.T) {
		r := valid
		r.Stdout += "  datapan catalog release verify\n"
		if err := validateRootHelp(r); err == nil {
			t.Fatal("expected error for leaked admin command")
		}
	})

	t.Run("catches non-empty stderr", func(t *testing.T) {
		r := valid
		r.Stderr = "warning"
		if err := validateRootHelp(r); err == nil {
			t.Fatal("expected error for non-empty stderr")
		}
	})
}

func TestValidateHelpAll(t *testing.T) {
	valid := cmdResult{
		ExitCode: 0,
		Stdout:   "datapan catalog release verify\ndatapan health observe\ndatapan codegen go\n",
	}
	if err := validateHelpAll(valid); err != nil {
		t.Fatalf("expected valid help all, got %v", err)
	}
	if err := validateHelpAll(cmdResult{ExitCode: 0, Stdout: "only short help"}); err == nil {
		t.Fatal("expected error when admin commands are missing")
	}
}

func TestValidatePreInitSearchNote(t *testing.T) {
	valid := cmdResult{
		ExitCode: 0,
		Stdout:   "  note: showing built-in sample catalog only; run 'datapan init' to download the full public catalog\n",
	}
	if err := validatePreInitSearchNote(valid); err != nil {
		t.Fatalf("expected valid note, got %v", err)
	}
	if err := validatePreInitSearchNote(cmdResult{ExitCode: 0, Stdout: "No matching specs."}); err == nil {
		t.Fatal("expected error when embedded sample note is missing")
	}
}

func TestValidateKeyFreeDryRunAndLiveBlocked(t *testing.T) {
	validDryRun := cmdResult{
		ExitCode: 0,
		Stdout:   "GET https://apis.data.go.kr/x?serviceKey=REDACTED\nAPI key not set yet\ndatapan access 15126469\n",
	}
	if err := validateKeyFreeDryRun(validDryRun); err != nil {
		t.Fatalf("expected valid dry-run, got %v", err)
	}
	if err := validateKeyFreeDryRun(cmdResult{ExitCode: 0, Stdout: "GET https://apis.data.go.kr/x?serviceKey=REAL"}); err == nil {
		t.Fatal("expected error when key is not redacted or setup steps missing")
	}

	if err := validateKeyFreeLiveBlocked(cmdResult{ExitCode: 3}); err != nil {
		t.Fatalf("expected exit 3 to pass, got %v", err)
	}
	if err := validateKeyFreeLiveBlocked(cmdResult{ExitCode: 0}); err == nil {
		t.Fatal("expected error when live call without key exits 0")
	}
}

func TestValidateTryNoDuplicates(t *testing.T) {
	valid := cmdResult{
		ExitCode: 0,
		Stdout: strings.Join([]string{
			"selected: 15126469",
			"  next:",
			"    show: datapan show 15126469",
			"    get: datapan get 15126469",
			"  export commands:",
			"    curl: datapan curl 15126469",
			"    openapi: datapan export --format openapi 15126469",
		}, "\r\n") + "\r\n",
	}
	if err := validateTryNoDuplicates(valid); err != nil {
		t.Fatalf("expected valid try output (CRLF), got %v", err)
	}

	dup := cmdResult{
		ExitCode: 0,
		Stdout: strings.Join([]string{
			"  next:",
			"    curl: datapan curl 15126469",
			"  export commands:",
			"    curl: datapan curl 15126469",
		}, "\n") + "\n",
	}
	if err := validateTryNoDuplicates(dup); err == nil {
		t.Fatal("expected error for duplicate command in try output")
	}
}

func TestValidateAccessNeutralPurpose(t *testing.T) {
	valid := cmdResult{ExitCode: 0, Stdout: "본인의 실제 이용 목적과 인증키 보관 방식을 직접 작성하세요.\n"}
	if err := validateAccessNeutralPurpose(cmdResult{ExitCode: 0, Stdout: valid.Stdout + "[프로젝트/서비스명]"}); err == nil {
		t.Fatal("expected error for generated purpose template")
	}
	if err := validateAccessNeutralPurpose(valid); err != nil {
		t.Fatalf("expected valid access output, got %v", err)
	}
	if err := validateAccessNeutralPurpose(cmdResult{ExitCode: 0, Stdout: valid.Stdout + "StatPan Datapan"}); err == nil {
		t.Fatal("expected error for leaked internal branding")
	}
	if err := validateAccessNeutralPurpose(cmdResult{ExitCode: 0, Stdout: "plain text without guidance"}); err == nil {
		t.Fatal("expected error for missing manual guidance")
	}
}

func TestValidateVersionParity(t *testing.T) {
	okA := cmdResult{ExitCode: 0, Stdout: `{"version":"0.1.47"}`}
	okB := cmdResult{ExitCode: 0, Stdout: `{"version":"0.1.47"}`}
	if err := validateVersionParity(okA, okB); err != nil {
		t.Fatalf("expected version parity to pass, got %v", err)
	}
	mismatch := cmdResult{ExitCode: 0, Stdout: `{"version":"0.1.46"}`}
	if err := validateVersionParity(okA, mismatch); err == nil {
		t.Fatal("expected error for version mismatch")
	}
	if err := validateVersionParity(okA, cmdResult{ExitCode: 0, Stdout: `{}`}); err == nil {
		t.Fatal("expected error for empty version")
	}
}
