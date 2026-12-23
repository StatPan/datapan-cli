package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDryRunWithoutAPIKeyShowsPreviewAndSetupSteps(t *testing.T) {
	t.Run("plain text dry-run succeeds without key", func(t *testing.T) {
		code, stdout, stderr := runTest(
			[]string{"get", "15126469", "--operation", "getRTMSDataSvcAptTrade", "DEAL_YMD=202501", "LAWD_CD=11110", "--dry-run"},
			fakeEnv{},
			nil,
		)
		if code != exitOK {
			t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		for _, want := range []string{
			"GET ",
			"serviceKey=REDACTED",
			"API key not set yet",
			"datapan access 15126469",
			`export DATAPAN_DATA_GO_KR_KEY="<YOUR_API_KEY>"`,
		} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("expected %q in stdout:\n%s", want, stdout)
			}
		}
	})

	t.Run("json dry-run succeeds without key", func(t *testing.T) {
		code, stdout, stderr := runTest(
			[]string{"get", "15126469", "--operation", "getRTMSDataSvcAptTrade", "DEAL_YMD=202501", "LAWD_CD=11110", "--dry-run", "--json"},
			fakeEnv{},
			nil,
		)
		if code != exitOK {
			t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("decode json: %v\n%s", err, stdout)
		}
		if payload["ok"] != true || payload["dry_run"] != true || payload["api_key_configured"] != false {
			t.Fatalf("unexpected payload: %v", payload)
		}
		if urlStr, _ := payload["url"].(string); !strings.Contains(urlStr, "serviceKey=REDACTED") {
			t.Fatalf("expected redacted url, got: %q", urlStr)
		}
	})

	t.Run("live call without key still fails with exitAuth", func(t *testing.T) {
		code, _, stderr := runTest(
			[]string{"get", "15126469", "--operation", "getRTMSDataSvcAptTrade", "DEAL_YMD=202501", "LAWD_CD=11110"},
			fakeEnv{},
			nil,
		)
		if code != exitAuth {
			t.Fatalf("code=%d want=%d stderr=%s", code, exitAuth, stderr)
		}
	})
}

func TestTryHumanOutputDoesNotDuplicateCommands(t *testing.T) {
	code, stdout, stderr := runTest(
		[]string{"try", "아파트", "DEAL_YMD=202501", "LAWD_CD=11110"},
		fakeEnv{},
		nil,
	)
	if code != exitOK {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "  next:\n") || !strings.Contains(stdout, "  export commands:\n") {
		t.Fatalf("expected next and export commands sections:\n%s", stdout)
	}
	seen := map[string]int{}
	inCommands := false
	for _, line := range strings.Split(stdout, "\n") {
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
			t.Fatalf("duplicate command in try output: %q\n%s", cmd, stdout)
		}
	}
}

func TestAccessPurposeTextIsNeutral(t *testing.T) {
	code, stdout, stderr := runTest([]string{"access", "15126469"}, fakeEnv{}, nil)
	if code != exitOK {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "[프로젝트/서비스명]") {
		t.Fatalf("expected neutral placeholder in access purpose text:\n%s", stdout)
	}
	for _, forbidden := range []string{"StatPan Datapan", "source-of-record", "runtime secret"} {
		if strings.Contains(stdout, forbidden) {
			t.Fatalf("unexpected internal term %q in access output:\n%s", forbidden, stdout)
		}
	}
}
