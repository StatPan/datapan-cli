package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCanonicalLinksContract(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{
			name: "install cli",
			got:  canonicalInstallLink("cli", "help"),
			want: "https://datapan.statpan.com/install?utm_source=datapan_cli&utm_medium=cli&utm_campaign=oss_quickstart&utm_content=help",
		},
		{
			name: "pricing docs without content",
			got:  canonicalPricingLink("docs", ""),
			want: "https://datapan.statpan.com/pricing?utm_source=datapan_cli&utm_medium=docs&utm_campaign=oss_quickstart",
		},
		{
			name: "waitlist docs",
			got:  canonicalWaitlistLink("docs", "readme_waitlist"),
			want: "https://datapan.statpan.com/waitlist?utm_source=datapan_cli&utm_medium=docs&utm_campaign=oss_quickstart&utm_content=readme_waitlist",
		},
		{
			name: "datasets index",
			got:  canonicalDatasetLink("", "cli", "help"),
			want: "https://datapan.statpan.com/datasets?utm_source=datapan_cli&utm_medium=cli&utm_campaign=oss_quickstart&utm_content=help",
		},
		{
			name: "dataset detail escapes id",
			got:  canonicalDatasetLink("15000001", "cli", "show"),
			want: "https://datapan.statpan.com/datasets/15000001?utm_source=datapan_cli&utm_medium=cli&utm_campaign=oss_quickstart&utm_content=show",
		},
		{
			name: "status error",
			got:  canonicalStatusLink("error", "registry_distribution_failed"),
			want: "https://status.statpan.com/datapan?utm_source=datapan_cli&utm_medium=error&utm_campaign=oss_quickstart&utm_content=registry_distribution_failed",
		},
		{
			name: "unknown medium falls back to cli",
			got:  canonicalInstallLink("invalid", "fallback"),
			want: "https://datapan.statpan.com/install?utm_source=datapan_cli&utm_medium=cli&utm_campaign=oss_quickstart&utm_content=fallback",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Fatalf("got %q, want %q", tc.got, tc.want)
			}
		})
	}
}

func TestHelpAndErrorsIncludeCanonicalLinks(t *testing.T) {
	t.Run("root help", func(t *testing.T) {
		code, stdout, stderr := runTest([]string{"--help"}, nil, nil)
		if code != exitOK {
			t.Fatalf("exit=%d stderr=%s", code, stderr)
		}
		for _, want := range []string{
			"https://datapan.statpan.com/install?utm_source=datapan_cli&utm_medium=cli&utm_campaign=oss_quickstart&utm_content=help",
			"https://datapan.statpan.com/datasets?utm_source=datapan_cli&utm_medium=cli&utm_campaign=oss_quickstart&utm_content=help",
			"https://status.statpan.com/datapan?utm_source=datapan_cli&utm_medium=cli&utm_campaign=oss_quickstart&utm_content=help",
		} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("expected %q in root help:\n%s", want, stdout)
			}
		}
	})

	t.Run("topic help", func(t *testing.T) {
		code, stdout, stderr := runTest([]string{"help", "search"}, nil, nil)
		if code != exitOK {
			t.Fatalf("exit=%d stderr=%s", code, stderr)
		}
		want := "Docs: https://datapan.statpan.com/install?utm_source=datapan_cli&utm_medium=cli&utm_campaign=oss_quickstart&utm_content=help_search"
		if !strings.Contains(stdout, want) {
			t.Fatalf("expected %q in topic help:\n%s", want, stdout)
		}
	})

	t.Run("missing auth json and text", func(t *testing.T) {
		want := "https://datapan.statpan.com/install?utm_source=datapan_cli&utm_medium=error&utm_campaign=oss_quickstart&utm_content=missing_auth"
		code, stdout, _ := runTest([]string{"catalog", "import", "data-go-kr", "--json"}, fakeEnv{}, nil)
		if code != exitAuth {
			t.Fatalf("json exit=%d want=%d stdout=%s", code, exitAuth, stdout)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("decode json: %v\n%s", err, stdout)
		}
		if payload["docs_url"] != want {
			t.Fatalf("docs_url=%v want=%q", payload["docs_url"], want)
		}

		code, _, stderr := runTest([]string{"catalog", "import", "data-go-kr"}, fakeEnv{}, nil)
		if code != exitAuth {
			t.Fatalf("text exit=%d want=%d stderr=%s", code, exitAuth, stderr)
		}
		if !strings.Contains(stderr, "docs: "+want) {
			t.Fatalf("expected docs link in stderr:\n%s", stderr)
		}
	})
}
