package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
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

func TestAccessRequiresApplicantPurpose(t *testing.T) {
	code, stdout, stderr := runTest([]string{"access", "15126469"}, fakeEnv{}, nil)
	if code != exitOK {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, purposeGuidance) {
		t.Fatalf("expected manual purpose guidance:\n%s", stdout)
	}
	for _, forbidden := range []string{"[프로젝트/서비스명]", "StatPan Datapan", "source-of-record", "runtime secret"} {
		if strings.Contains(stdout, forbidden) {
			t.Fatalf("unexpected internal term %q in access output:\n%s", forbidden, stdout)
		}
	}
}

func TestRootHelpIsStreamlinedAndLinksToHelpAll(t *testing.T) {
	code, stdout, stderr := runTest([]string{"--help"}, fakeEnv{}, nil)
	if code != exitOK {
		t.Fatalf("root help exit=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{
		"Quickstart:",
		"Core commands:",
		"datapan help all",
		"Links:",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("expected %q in root help:\n%s", want, stdout)
		}
	}
	for _, hidden := range []string{
		"catalog release verify",
		"health observe",
		"codegen go",
	} {
		if strings.Contains(stdout, hidden) {
			t.Fatalf("expected admin command %q to be moved out of root help:\n%s", hidden, stdout)
		}
	}

	code, allOut, allErr := runTest([]string{"help", "all"}, fakeEnv{}, nil)
	if code != exitOK {
		t.Fatalf("help all exit=%d stderr=%s", code, allErr)
	}
	for _, want := range []string{
		"catalog release verify",
		"datapan studio",
		"datapan codegen go",
		"health observe",
	} {
		if !strings.Contains(allOut, want) {
			t.Fatalf("expected %q in help all:\n%s", want, allOut)
		}
	}

	code, adminOut, adminErr := runTest([]string{"help", "admin"}, fakeEnv{}, nil)
	allBody, _, _ := strings.Cut(allOut, "\nDocs: ")
	adminBody, _, _ := strings.Cut(adminOut, "\nDocs: ")
	if code != exitOK || adminBody != allBody {
		t.Fatalf("help admin exit=%d stderr=%s match=%v", code, adminErr, adminBody == allBody)
	}
}

func TestInitProgressWritesToStderrInHumanModeAndStaysSilentInJSON(t *testing.T) {
	registry := `[{"id":"100","title":"테스트 API","provider":"data.go.kr","priority":"P2","operations":[{"name":"목록","endpoint":"https://apis.data.go.kr/test/list"}]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case defaultDatapanRegistryReleaseAPI:
			return &http.Response{
				StatusCode: 200,
				Body: io.NopCloser(strings.NewReader(`{
					"tag_name": "vtest",
					"assets": [
						{"name": "datapan-registry-vtest.zip", "browser_download_url": "https://example.test/init-registry.zip"}
					]
				}`)),
				Header: make(http.Header),
			}, nil
		case "https://example.test/init-registry.zip":
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
			}, nil
		default:
			t.Fatalf("unexpected URL: %s", req.URL.String())
			return nil, nil
		}
	})

	t.Run("human mode writes progress to stderr", func(t *testing.T) {
		t.Chdir(t.TempDir())
		code, stdout, stderr := runTest([]string{"init"}, fakeEnv{}, client)
		if code != exitOK {
			t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		for _, want := range []string{
			"[1/4] Checking latest public Registry release...",
			"[2/4] Downloading Registry release archive...",
			"[4/4] Verifying digests and saving to ",
		} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("expected %q in stderr:\n%s", want, stderr)
			}
			if strings.Contains(stdout, want) {
				t.Fatalf("unexpected progress line %q in stdout:\n%s", want, stdout)
			}
		}
		if !strings.Contains(stdout, "Datapan initialized.") {
			t.Fatalf("expected init summary in stdout:\n%s", stdout)
		}
	})

	t.Run("json mode emits no progress lines", func(t *testing.T) {
		t.Chdir(t.TempDir())
		code, stdout, stderr := runTest([]string{"init", "--json"}, fakeEnv{}, client)
		if code != exitOK {
			t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("decode json: %v\nstdout=%s\nstderr=%s", err, stdout, stderr)
		}
		if payload["ok"] != true {
			t.Fatalf("unexpected payload: %v", payload)
		}
		if stderr != "" {
			t.Fatalf("expected empty stderr in json mode, got:\n%s", stderr)
		}
		if strings.Contains(stdout, "[1/4]") || strings.Contains(stdout, "[2/4]") || strings.Contains(stdout, "[4/4]") {
			t.Fatalf("unexpected progress line in json stdout:\n%s", stdout)
		}
	})
}

func TestSearchBeforeInitShowsEmbeddedSampleNote(t *testing.T) {
	t.Chdir(t.TempDir())

	t.Run("matching search prints embedded note", func(t *testing.T) {
		code, stdout, stderr := runTest([]string{"search", "실거래", "--limit", "1"}, fakeEnv{}, nil)
		if code != exitOK {
			t.Fatalf("code=%d stderr=%s", code, stderr)
		}
		if !strings.Contains(stdout, "built-in sample catalog only; run 'datapan init'") {
			t.Fatalf("expected embedded sample note:\n%s", stdout)
		}
	})

	t.Run("no-match search prints embedded note", func(t *testing.T) {
		code, stdout, stderr := runTest([]string{"search", "존재하지않는키워드xyz"}, fakeEnv{}, nil)
		if code != exitOK {
			t.Fatalf("code=%d stderr=%s", code, stderr)
		}
		if !strings.Contains(stdout, "built-in sample catalog only; run 'datapan init'") {
			t.Fatalf("expected embedded sample note on empty search:\n%s", stdout)
		}
	})

	t.Run("json output stays valid json", func(t *testing.T) {
		code, stdout, stderr := runTest([]string{"search", "실거래", "--limit", "1", "--json"}, fakeEnv{}, nil)
		if code != exitOK {
			t.Fatalf("code=%d stderr=%s", code, stderr)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("decode json: %v\n%s", err, stdout)
		}
		if payload["ok"] != true {
			t.Fatalf("unexpected payload: %v", payload)
		}
	})
}

func TestSearchWithExternalResultsShowsCallReadyTip(t *testing.T) {
	registryPath := filepath.Join(t.TempDir(), "registry.json")
	data := `[
		{"id":"ready-1","title":"아파트 실거래 API","provider":"data.go.kr","priority":"P0","operations":[{"name":"목록","endpoint":"https://apis.data.go.kr/test/ready"}]},
		{"id":"ext-1","title":"아파트 외부 포털 API","provider":"data.go.kr","priority":"P2","operations":[{"name":"목록","endpoint":"https://partner.example.test/api"}]}
	]`
	if err := osWriteFile(registryPath, []byte(data)); err != nil {
		t.Fatal(err)
	}
	env := fakeEnv{"DATAPAN_REGISTRY_PATH": registryPath}

	code, stdout, stderr := runTest([]string{"search", "아파트"}, env, nil)
	if code != exitOK {
		t.Fatalf("code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, `Run 'datapan search "아파트" --call-ready'`) {
		t.Fatalf("expected --call-ready tip:\n%s", stdout)
	}

	code, readyOut, readyErr := runTest([]string{"search", "아파트", "--call-ready"}, env, nil)
	if code != exitOK {
		t.Fatalf("code=%d stderr=%s", code, readyErr)
	}
	if strings.Contains(readyOut, "some results need an external portal") {
		t.Fatalf("did not expect external portal tip when --call-ready is set:\n%s", readyOut)
	}
	if !strings.Contains(readyOut, "ready-1") || strings.Contains(readyOut, "ext-1") {
		t.Fatalf("expected only call-ready result:\n%s", readyOut)
	}
}
