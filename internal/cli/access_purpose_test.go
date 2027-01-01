package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAccessApplicantPurpose(t *testing.T) {
	t.Chdir(t.TempDir())
	oldOpen, oldCopy := openURLFunc, copyToClipboardFunc
	defer func() { openURLFunc, copyToClipboardFunc = oldOpen, oldCopy }()
	var copies []string
	opens := 0
	openURLFunc = func(string) error { opens++; return nil }
	copyToClipboardFunc = func(s string) error { copies = append(copies, s); return nil }
	for _, cmd := range []string{"access", "apply"} {
		for _, flag := range []string{"", "--purpose", "--copy-purpose", "--start", "--open"} {
			args := []string{cmd, "15126469"}
			if flag != "" {
				args = append(args, flag)
			}
			for _, automation := range []bool{false, true} {
				if automation {
					args = append(args, "--json")
				}
				opens = 0
				code, out, errOut := runTest(args, nil, nil)
				if code != exitOK || errOut != "" || len(copies) != 0 || !strings.Contains(out, purposeGuidance) || strings.Contains(out, "Paste the purpose") || strings.Contains(out, "StatPan Datapan은") {
					t.Fatalf("%v: code=%d copies=%q %s %s", args, code, copies, out, errOut)
				}
				wantOpen := 0
				if flag == "--open" || flag == "--start" {
					wantOpen = 1
				}
				if opens != wantOpen {
					t.Fatalf("%v opens=%d", args, opens)
				}
				if automation {
					var r map[string]any
					if json.Unmarshal([]byte(out), &r) != nil || r["purpose_text"] != "" || r["purpose_required"] != true || r["purpose_copied"] != false || r["purpose_guidance"] != purposeGuidance {
						t.Fatal(out)
					}
				}
			}
		}
	}
	opens = 0
	for _, flags := range [][]string{{"--copy-purpose="}, {"--copy-purpose=  "}, {"--copy-purpose=A", "--copy-purpose=B"}, {"--copy-purpose", "--copy-purpose=A"}} {
		code, _, _ := runTest(append([]string{"access", "15126469", "--start"}, flags...), nil, nil)
		if code != exitUsage || opens != 0 || len(copies) != 0 {
			t.Fatalf("%v code=%d opens=%d copies=%q", flags, code, opens, copies)
		}
	}
	const text = "  직접 작성=테스트\n두 번째 줄  "
	code, out, errOut := runTest([]string{"access", "15126469", "--copy-purpose=" + text, "--json"}, nil, nil)
	var r map[string]any
	if code != exitOK || len(copies) != 1 || copies[0] != text || json.Unmarshal([]byte(out), &r) != nil || r["purpose_text"] != text || r["purpose_required"] != false || r["purpose_copied"] != true {
		t.Fatalf("code=%d copies=%q %s %s", code, copies, out, errOut)
	}
}
