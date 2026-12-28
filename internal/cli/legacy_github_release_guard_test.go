package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestCatalogInstallAndInitNeverFallbackToGitHubOnHuggingFaceFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		args func(output string) []string
	}{
		{
			name: "catalog install",
			args: func(output string) []string {
				return []string{"catalog", "install", "datapan-registry", "--registry", output, "--json"}
			},
		},
		{
			name: "init",
			args: func(output string) []string {
				return []string{"init", "--registry", output, "--json"}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			output := filepath.Join(t.TempDir(), "registry.json")
			var urls []string
			client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				urls = append(urls, req.URL.String())
				if strings.Contains(strings.ToLower(req.URL.Host), "github.com") {
					t.Fatalf("must never fall back to GitHub Releases: %s", req.URL)
				}
				return nil, errors.New("simulated huggingface outage")
			})
			code, stdout, stderr := runTest(tc.args(output), nil, client)
			if code != exitRequest || stderr != "" {
				t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
			}
			if len(urls) != 1 || urls[0] != defaultDatapanRegistryReleaseAPI {
				t.Fatalf("expected single HF attempt without fallback, got %#v", urls)
			}
			if !strings.Contains(stdout, `"error": "registry_distribution_failed"`) || !strings.Contains(stdout, `"category": "distribution_unavailable"`) {
				t.Fatalf("expected HF distribution failure payload: %s", stdout)
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatalf("failed install should not write registry: %v", err)
			}
		})
	}
}

func TestLegacyStatPanGitHubReleaseBlockedByDefault(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		json bool
	}{
		{
			name: "catalog install github api latest json",
			args: []string{"catalog", "install", "datapan-registry", "--release-url", defaultDatapanRegistryGitHubReleaseAPI, "--json"},
			json: true,
		},
		{
			name: "catalog install github api latest human",
			args: []string{"catalog", "install", "datapan-registry", "--release-url", defaultDatapanRegistryGitHubReleaseAPI},
			json: false,
		},
		{
			name: "catalog install github web latest",
			args: []string{"catalog", "install", "datapan-registry", "--release-url", "https://github.com/StatPan/datapan-registry/releases/latest", "--json"},
			json: true,
		},
		{
			name: "catalog install github web frozen tag",
			args: []string{"catalog", "install", "datapan-registry", "--release-url", "https://github.com/StatPan/datapan-registry/releases/tag/v2026.07.15", "--json"},
			json: true,
		},
		{
			name: "catalog install github api lowercase repo",
			args: []string{"catalog", "install", "datapan-registry", "--release-url", "https://api.github.com/repos/statpan/datapan-registry/releases/tags/v2026.07.15", "--json"},
			json: true,
		},
		{
			name: "catalog install direct github release asset url",
			args: []string{"catalog", "install", "datapan-registry", "--url", "https://github.com/StatPan/datapan-registry/releases/download/v2026.07.15/datapan-registry-v2026.07.15.zip", "--json"},
			json: true,
		},
		{
			name: "init github api latest json",
			args: []string{"init", "--release-url", defaultDatapanRegistryGitHubReleaseAPI, "--json"},
			json: true,
		},
		{
			name: "init github web latest human",
			args: []string{"init", "--release-url", "https://github.com/StatPan/datapan-registry/releases/latest"},
			json: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			requests := 0
			client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				t.Fatalf("blocked legacy GitHub Release must not make HTTP requests, got %s", req.URL)
				return nil, nil
			})
			code, stdout, stderr := runTest(tc.args, nil, client)
			if code != exitRequest {
				t.Fatalf("code=%d want=%d stdout=%s stderr=%s", code, exitRequest, stdout, stderr)
			}
			if requests != 0 {
				t.Fatalf("expected 0 HTTP requests, got %d", requests)
			}
			out := stdout
			if !tc.json {
				out = stderr
			}
			for _, want := range []string{
				"legacy_github_release_blocked",
				"v2026.07.15",
				"StatPan/datapan-registry",
				defaultDatapanRegistryReleaseAPI,
				"--allow-legacy-github-release",
			} {
				if !strings.Contains(out, want) {
					t.Fatalf("expected %q in output:\nstdout=%s\nstderr=%s", want, stdout, stderr)
				}
			}
			if tc.json && stderr != "" {
				t.Fatalf("expected empty stderr in JSON mode, got %s", stderr)
			}
			if _, err := os.Stat(defaultRegistryPath); !os.IsNotExist(err) {
				t.Fatalf("blocked install should not create registry: %v", err)
			}
			if _, err := os.Stat(defaultRegistryInstallProvenancePath); !os.IsNotExist(err) {
				t.Fatalf("blocked install should not create provenance: %v", err)
			}
		})
	}
}

func TestLegacyStatPanPayloadSubstitutionBlockedWithoutOptIn(t *testing.T) {
	for _, tc := range []struct {
		name       string
		releaseURL string
		body       string
	}{
		{
			name:       "frozen tag via default HF endpoint",
			releaseURL: defaultDatapanRegistryReleaseAPI,
			body:       `{"tag_name":"v2026.07.15","assets":[{"name":"datapan-registry-v2026.07.15.zip","browser_download_url":"https://example.test/frozen.zip"}]}`,
		},
		{
			name:       "legacy StatPan GitHub asset via custom mirror",
			releaseURL: "https://mirror.example.test/release.json",
			body:       `{"tag_name":"vcustom","assets":[{"name":"datapan-registry.zip","browser_download_url":"https://github.com/StatPan/datapan-registry/releases/download/v2026.07.15/datapan-registry-v2026.07.15.zip"}]}`,
		},
		{
			name:       "frozen tag via custom mirror",
			releaseURL: "https://mirror.example.test/release.json",
			body:       `{"tag_name":"v2026.07.15","assets":[{"name":"datapan-registry-v2026.07.15.zip","browser_download_url":"https://mirror.example.test/registry.zip"}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			requests := 0
			client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.String() != tc.releaseURL {
					t.Fatalf("must not download asset from blocked legacy payload: %s", req.URL)
				}
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(strings.NewReader(tc.body)),
					Header:     make(http.Header),
				}, nil
			})
			args := []string{"catalog", "install", "datapan-registry", "--release-url", tc.releaseURL, "--json"}
			code, stdout, stderr := runTest(args, nil, client)
			if code != exitRequest || stderr != "" || requests != 1 {
				t.Fatalf("code=%d requests=%d stdout=%s stderr=%s", code, requests, stdout, stderr)
			}
			if !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
				t.Fatalf("expected legacy_github_release_blocked error: %s", stdout)
			}
		})
	}
}

func TestLegacyStatPanGitHubReleaseAllowedWithExplicitOptInAndWarning(t *testing.T) {
	registry := `[{"id":"100","title":"테스트 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)

	for _, tc := range []struct {
		name   string
		args   []string
		isJSON bool
	}{
		{
			name:   "catalog install json with opt-in",
			args:   []string{"catalog", "install", "datapan-registry", "--release-url", defaultDatapanRegistryGitHubReleaseAPI, "--allow-legacy-github-release", "--json"},
			isJSON: true,
		},
		{
			name:   "init human with opt-in",
			args:   []string{"init", "--release-url", "https://github.com/StatPan/datapan-registry/releases/tag/v2026.07.15", "--allow-legacy-github-release"},
			isJSON: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.String() {
				case defaultDatapanRegistryGitHubReleaseAPI, "https://api.github.com/repos/StatPan/datapan-registry/releases/tags/v2026.07.15":
					return &http.Response{
						StatusCode: 200,
						Body: io.NopCloser(strings.NewReader(`{
							"tag_name": "v2026.07.15",
							"assets": [{"name": "datapan-registry-v2026.07.15.zip", "browser_download_url": "https://example.test/legacy.zip"}]
						}`)),
						Header: make(http.Header),
					}, nil
				case "https://example.test/legacy.zip":
					return &http.Response{
						StatusCode: 200,
						Body:       io.NopCloser(bytes.NewReader(zipData)),
						Header:     make(http.Header),
					}, nil
				default:
					t.Fatalf("unexpected URL: %s", req.URL)
					return nil, nil
				}
			})
			code, stdout, stderr := runTest(tc.args, nil, client)
			if code != exitOK {
				t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
			}
			if tc.isJSON {
				if stderr != "" {
					t.Fatalf("expected empty stderr in JSON mode, got %s", stderr)
				}
				if !strings.Contains(stdout, `"legacy_source_warning"`) || !strings.Contains(stdout, "v2026.07.15") {
					t.Fatalf("expected legacy_source_warning in JSON payload: %s", stdout)
				}
			} else {
				if !strings.Contains(stdout, "warning: legacy StatPan/datapan-registry GitHub Releases") {
					t.Fatalf("expected legacy warning in human output:\n%s", stdout)
				}
			}
		})
	}
}

func TestNonStatPanCustomGitHubReleaseRemainsAllowedWithoutOptIn(t *testing.T) {
	t.Chdir(t.TempDir())
	output := filepath.Join(t.TempDir(), "registry.json")
	registry := `[{"id":"105","title":"커스텀 릴리스 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	var urls []string
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		urls = append(urls, req.URL.String())
		switch req.URL.String() {
		case "https://api.github.com/repos/example-org/custom-registry/releases/tags/v1.0.0":
			return &http.Response{
				StatusCode: 200,
				Body: io.NopCloser(strings.NewReader(`{
					"tag_name": "v1.0.0",
					"assets": [{"name": "custom-registry-v1.0.0.zip", "browser_download_url": "https://example.test/custom.zip"}]
				}`)),
				Header: make(http.Header),
			}, nil
		case "https://example.test/custom.zip":
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
			}, nil
		default:
			t.Fatalf("unexpected URL: %s", req.URL)
			return nil, nil
		}
	})
	code, stdout, stderr := runTest([]string{"catalog", "install", "datapan-registry", "--registry", output, "--release-url", "https://github.com/example-org/custom-registry/releases/tag/v1.0.0", "--json"}, nil, client)
	if code != exitOK || stderr != "" {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if len(urls) != 2 || urls[0] != "https://api.github.com/repos/example-org/custom-registry/releases/tags/v1.0.0" {
		t.Fatalf("unexpected URLs: %#v", urls)
	}
	if strings.Contains(stdout, "legacy_source_warning") {
		t.Fatalf("non-StatPan custom GitHub release should not emit legacy warning: %s", stdout)
	}
}

func TestStatusAndDoctorFlagLegacyGitHubProvenanceAsStaleNeverCurrent(t *testing.T) {
	registry := `[{"id":"local-1","title":"레거시 설치 Registry API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(registry)))

	for _, tc := range []struct {
		name       string
		provenance registryInstallProvenance
	}{
		{
			name: "legacy github latest api and v2026.07.15 tag",
			provenance: registryInstallProvenance{
				SchemaVersion:  "datapan.registry-install.v1",
				InstalledAt:    "2026-07-15T00:00:00Z",
				Provider:       "datapan-registry",
				RegistryPath:   defaultRegistryPath,
				RegistrySHA256: sum,
				ReleaseTag:     "v2026.07.15",
				ReleaseAPIURL:  defaultDatapanRegistryGitHubReleaseAPI,
				AssetURL:       "https://github.com/StatPan/datapan-registry/releases/download/v2026.07.15/datapan-registry-v2026.07.15.zip",
				PinMode:        "latest",
				SourceMode:     "default_installed",
				Distribution:   "github_release",
			},
		},
		{
			name: "legacy github release tag web url",
			provenance: registryInstallProvenance{
				SchemaVersion:  "datapan.registry-install.v1",
				InstalledAt:    "2026-07-15T00:00:00Z",
				Provider:       "datapan-registry",
				RegistryPath:   defaultRegistryPath,
				RegistrySHA256: sum,
				ReleaseTag:     "v2026.07.15",
				ReleaseAPIURL:  "https://github.com/StatPan/datapan-registry/releases/tag/v2026.07.15",
				AssetURL:       "https://example.test/legacy.zip",
				PinMode:        "pinned",
				SourceMode:     "default_installed",
			},
		},
		{
			name: "legacy v2026.07 tag even with empty release api url",
			provenance: registryInstallProvenance{
				SchemaVersion:  "datapan.registry-install.v1",
				InstalledAt:    "2026-07-15T00:00:00Z",
				Provider:       "datapan-registry",
				RegistryPath:   defaultRegistryPath,
				RegistrySHA256: sum,
				ReleaseTag:     "v2026.07.15",
				AssetURL:       "https://example.test/legacy.zip",
				PinMode:        "pinned",
				SourceMode:     "default_installed",
			},
		},
		{
			name: "direct url to legacy github release download without tag",
			provenance: registryInstallProvenance{
				SchemaVersion:  "datapan.registry-install.v1",
				InstalledAt:    "2026-07-15T00:00:00Z",
				Provider:       "datapan-registry",
				RegistryPath:   defaultRegistryPath,
				RegistrySHA256: sum,
				AssetURL:       "https://github.com/StatPan/datapan-registry/releases/download/v2026.07.15/datapan-registry-v2026.07.15.zip",
				PinMode:        "direct_url",
				SourceMode:     "default_installed",
			},
		},
		{
			name: "legacy v2026.06 tag provenance",
			provenance: registryInstallProvenance{
				SchemaVersion:  "datapan.registry-install.v1",
				InstalledAt:    "2026-06-25T00:00:00Z",
				Provider:       "datapan-registry",
				RegistryPath:   defaultRegistryPath,
				RegistrySHA256: sum,
				ReleaseTag:     "v2026.06.25.24",
				AssetURL:       "https://example.test/june.zip",
				PinMode:        "pinned",
				SourceMode:     "default_installed",
			},
		},
		{
			name: "direct url to legacy objects.githubusercontent.com asset",
			provenance: registryInstallProvenance{
				SchemaVersion:  "datapan.registry-install.v1",
				InstalledAt:    "2026-07-15T00:00:00Z",
				Provider:       "datapan-registry",
				RegistryPath:   defaultRegistryPath,
				RegistrySHA256: sum,
				AssetURL:       "https://objects.githubusercontent.com/github-production-release-asset-2e65be/123/456?response-content-disposition=attachment%3B%20filename%3Ddatapan-registry-v2026.07.15.zip",
				PinMode:        "direct_url",
				SourceMode:     "default_installed",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.MkdirAll(filepath.Dir(defaultRegistryPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := osWriteFile(defaultRegistryPath, []byte(registry)); err != nil {
				t.Fatal(err)
			}
			data, err := jsonIndentedBytes(tc.provenance)
			if err != nil {
				t.Fatal(err)
			}
			if err := osWriteFile(defaultRegistryInstallProvenancePath, data); err != nil {
				t.Fatal(err)
			}
			client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Fatalf("legacy provenance status/doctor must not query GitHub Releases or report current via network: %s", req.URL)
				return nil, nil
			})

			for _, cmd := range []string{"status", "doctor"} {
				code, stdout, stderr := runTest([]string{cmd, "--json"}, nil, client)
				if code != exitOK || stderr != "" {
					t.Fatalf("%s --json: code=%d stdout=%s stderr=%s", cmd, code, stdout, stderr)
				}
				var payload struct {
					RegistryRelease registryReleaseStatus `json:"registry_release"`
					RegistryTrust   registryTrustContext  `json:"registry_trust"`
					NextSteps       []string              `json:"next_steps"`
				}
				if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
					t.Fatalf("decode %s JSON: %v\n%s", cmd, err, stdout)
				}
				rr := payload.RegistryRelease
				if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current {
					t.Fatalf("%s expected stale=true current=false, got stale=%v current=%v", cmd, rr.Stale, rr.Current)
				}
				if !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
					t.Fatalf("%s expected legacy_source=true reason=legacy_github_release_source, got legacy=%t reason=%q", cmd, rr.LegacySource, rr.Reason)
				}
				if !strings.Contains(rr.Warning, "v2026.07.15") || !strings.Contains(rr.Warning, "Hugging Face") {
					t.Fatalf("%s expected actionable Hugging Face migration warning, got %q", cmd, rr.Warning)
				}
				if len(rr.NextSteps) == 0 || rr.NextSteps[0] != "datapan catalog install datapan-registry --json" {
					t.Fatalf("%s expected refresh next step in registry_release, got %#v", cmd, rr.NextSteps)
				}
				if len(payload.NextSteps) == 0 || payload.NextSteps[0] != "datapan catalog install datapan-registry --json" {
					t.Fatalf("%s expected refresh next step first in top-level next_steps, got %#v", cmd, payload.NextSteps)
				}
				if !slices.Contains(payload.RegistryTrust.ReasonCodes, "legacy_github_release_source") {
					t.Fatalf("%s expected legacy_github_release_source in registry_trust.reason_codes, got %#v", cmd, payload.RegistryTrust.ReasonCodes)
				}

				code, humanOut, humanErr := runTest([]string{cmd}, nil, client)
				if code != exitOK || humanErr != "" {
					t.Fatalf("%s human: code=%d stdout=%s stderr=%s", cmd, code, humanOut, humanErr)
				}
				for _, want := range []string{
					"(stale: legacy GitHub Release source)",
					"warning: legacy StatPan/datapan-registry GitHub Releases",
					"state: legacy_github_release_source",
					"next: datapan catalog install datapan-registry --json",
				} {
					if !strings.Contains(humanOut, want) {
						t.Fatalf("%s human output missing %q:\n%s", cmd, want, humanOut)
					}
				}
				if strings.Contains(humanOut, "(current)") {
					t.Fatalf("%s human output must never report legacy provenance as current:\n%s", cmd, humanOut)
				}
			}
		})
	}
}

func TestReleaseURLForLatestCheckRedirectsLegacyStatPanGitHubToHuggingFace(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{
			in:   defaultDatapanRegistryGitHubReleaseAPI,
			want: defaultDatapanRegistryReleaseAPI,
		},
		{
			in:   "https://api.github.com/repos/StatPan/datapan-registry/releases/tags/v2026.07.15",
			want: defaultDatapanRegistryReleaseAPI,
		},
		{
			in:   "https://github.com/StatPan/datapan-registry/releases/tag/v2026.07.15",
			want: defaultDatapanRegistryReleaseAPI,
		},
		{
			in:   "https://github.com/example-org/custom-registry/releases/tag/v1.0.0",
			want: "https://api.github.com/repos/example-org/custom-registry/releases/latest",
		},
		{
			in:   "",
			want: defaultDatapanRegistryReleaseAPI,
		},
	} {
		if got := releaseURLForLatestCheck(tc.in); got != tc.want {
			t.Fatalf("releaseURLForLatestCheck(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLegacyGitHubReleaseURLAndTagMatching(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{name: "api latest", raw: "https://api.github.com/repos/StatPan/datapan-registry/releases/latest", want: true},
		{name: "api .git suffix", raw: "https://api.github.com/repos/StatPan/datapan-registry.git/releases/latest", want: true},
		{name: "web .git suffix", raw: "https://github.com/StatPan/datapan-registry.git/releases/tag/v2026.07.15", want: true},
		{name: "api trailing fqdn dot", raw: "https://api.github.com./repos/StatPan/datapan-registry/releases/latest", want: true},
		{name: "web trailing fqdn dot", raw: "https://github.com./StatPan/datapan-registry/releases/latest", want: true},
		{name: "www host", raw: "https://www.github.com/StatPan/datapan-registry/releases/latest", want: true},
		{name: "www trailing dot", raw: "https://www.github.com./StatPan/datapan-registry/releases/tag/v2026.07.15", want: true},
		{name: "uppercase host and repo", raw: "https://API.GITHUB.COM/repos/STATPAN/DATAPAN-REGISTRY/releases/latest", want: true},
		{name: "explicit port 443", raw: "https://github.com:443/StatPan/datapan-registry/releases/latest", want: true},
		{name: "query params", raw: "https://api.github.com/repos/StatPan/datapan-registry/releases/latest?per_page=1", want: true},
		{name: "trailing slash", raw: "https://api.github.com/repos/StatPan/datapan-registry/releases/", want: true},
		{name: "path traversal", raw: "https://api.github.com/repos/StatPan/other/../datapan-registry/releases/latest", want: true},
		{name: "objects.githubusercontent.com v2026.07 disposition", raw: "https://objects.githubusercontent.com/github-production-release-asset-2e65be/123/456?response-content-disposition=attachment%3B%20filename%3Ddatapan-registry-v2026.07.15.zip", want: true},
		{name: "objects.githubusercontent.com trailing dot v2026.06 filename", raw: "https://objects.githubusercontent.com./github-production-release-asset-2e65be/123/456?filename=datapan-registry-v2026.06.25.24.zip", want: true},
		{name: "release-assets.githubusercontent.com rfc5987 disposition", raw: "https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/123/456?response-content-disposition=attachment%3B%20filename%2A%3DUTF-8%27%27datapan-registry-v2026.07.15.zip", want: true},
		{name: "release-assets.githubusercontent.com repo path", raw: "https://release-assets.githubusercontent.com/StatPan/datapan-registry/releases/download/v2026.07.15/registry.zip", want: true},
		{name: "non-statpan objects.githubusercontent.com allowed", raw: "https://objects.githubusercontent.com/github-production-release-asset-2e65be/999999/12345?response-content-disposition=attachment%3B%20filename%3Dcustom-registry-v1.0.0.zip", want: false},
		{name: "non-statpan release-assets.githubusercontent.com allowed", raw: "https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/999999/12345?filename=custom-registry-v2.0.0.zip", want: false},
		{name: "non-statpan github repo allowed", raw: "https://github.com/example-org/custom-registry/releases/tag/v1.0.0", want: false},
		{name: "statpan datapan-cli repo allowed", raw: "https://api.github.com/repos/StatPan/datapan-cli/releases/latest", want: false},
		{name: "canonical huggingface allowed", raw: defaultDatapanRegistryReleaseAPI, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isLegacyDatapanRegistryGitHubReleaseURL(tc.raw); got != tc.want {
				t.Fatalf("isLegacyDatapanRegistryGitHubReleaseURL(%q) = %t, want %t", tc.raw, got, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		tag  string
		want bool
	}{
		{"v2026.07.15", true},
		{"V2026.07.01", true},
		{"v2026.06.24", true},
		{"v2026.06.25.24", true},
		{"v1.0.0", false},
		{"vtest", false},
		{strings.Repeat("a", 40), false},
	} {
		if got := isLegacyDatapanRegistryReleaseTag(tc.tag); got != tc.want {
			t.Fatalf("isLegacyDatapanRegistryReleaseTag(%q) = %t, want %t", tc.tag, got, tc.want)
		}
	}
}

func TestLegacyGitHubReleaseHTTP3xxRedirectBlocked(t *testing.T) {
	for _, tc := range []struct {
		name     string
		flag     string
		location string
	}{
		{
			name:     "url 302 to legacy github release download",
			flag:     "--url",
			location: "https://github.com/StatPan/datapan-registry/releases/download/v2026.07.15/datapan-registry-v2026.07.15.zip",
		},
		{
			name:     "release-url 302 to legacy github api latest",
			flag:     "--release-url",
			location: "https://api.github.com/repos/StatPan/datapan-registry/releases/latest",
		},
		{
			name:     "url 302 to legacy objects.githubusercontent.com asset",
			flag:     "--url",
			location: "https://objects.githubusercontent.com/github-production-release-asset-2e65be/123/456?response-content-disposition=attachment%3B%20filename%3Ddatapan-registry-v2026.07.15.zip",
		},
		{
			name:     "url 302 to legacy release-assets.githubusercontent.com v2026.06 asset",
			flag:     "--url",
			location: "https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/123/456?response-content-disposition=attachment%3B%20filename%3Ddatapan-registry-v2026.06.25.24.zip",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, tc.location, http.StatusFound)
			}))
			defer redirectServer.Close()

			for _, clientTC := range []struct {
				name   string
				client HTTPClient
			}{
				{name: "RealHTTPClient", client: RealHTTPClient{}},
				{name: "std http.Client", client: redirectServer.Client()},
			} {
				t.Run(clientTC.name, func(t *testing.T) {
					t.Chdir(t.TempDir())
					code, stdout, stderr := runTest(
						[]string{"catalog", "install", "datapan-registry", tc.flag, redirectServer.URL + "/redirect", "--json"},
						nil,
						clientTC.client,
					)
					if code != exitRequest || stderr != "" {
						t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
					}
					if !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
						t.Fatalf("expected redirect to fail closed with legacy_github_release_blocked: %s", stdout)
					}
					if _, err := os.Stat(defaultRegistryPath); !os.IsNotExist(err) {
						t.Fatalf("blocked redirect should not write registry: %v", err)
					}
				})
			}
		})
	}

	t.Run("benign 302 redirect still succeeds on RealHTTPClient", func(t *testing.T) {
		t.Chdir(t.TempDir())
		registry := `[{"id":"301","title":"리다이렉트 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
		zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
		targetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipData)
		}))
		defer targetServer.Close()

		redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, targetServer.URL+"/custom-registry-v1.0.0.zip", http.StatusFound)
		}))
		defer redirectServer.Close()

		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--url", redirectServer.URL + "/download", "--json"},
			nil,
			RealHTTPClient{},
		)
		if code != exitOK || stderr != "" || !strings.Contains(stdout, `"specs": 1`) {
			t.Fatalf("benign redirect failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
	})
}

func TestLegacyGitHubReleaseCustomHTTPClientPostResponseRedirectGuard(t *testing.T) {
	registry := `[{"id":"302","title":"후처리 리다이렉트 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)

	for _, tc := range []struct {
		name      string
		finalURL  string
		wantBlock bool
	}{
		{
			name:      "legacy github download final url blocked",
			finalURL:  "https://github.com/StatPan/datapan-registry/releases/download/v2026.07.15/datapan-registry-v2026.07.15.zip",
			wantBlock: true,
		},
		{
			name:      "legacy objects.githubusercontent.com final url blocked",
			finalURL:  "https://objects.githubusercontent.com/github-production-release-asset-2e65be/123/456?response-content-disposition=attachment%3B%20filename%3Ddatapan-registry-v2026.07.15.zip",
			wantBlock: true,
		},
		{
			name:      "legacy release-assets.githubusercontent.com final url blocked",
			finalURL:  "https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/123/456?filename=datapan-registry-v2026.06.24.zip",
			wantBlock: true,
		},
		{
			name:      "non-statpan objects.githubusercontent.com final url allowed",
			finalURL:  "https://objects.githubusercontent.com/github-production-release-asset-2e65be/999999/12345?response-content-disposition=attachment%3B%20filename%3Dcustom-registry-v1.0.0.zip",
			wantBlock: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			parsedFinal, err := url.Parse(tc.finalURL)
			if err != nil {
				t.Fatal(err)
			}
			client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				finalReq := req.Clone(req.Context())
				finalReq.URL = parsedFinal
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(bytes.NewReader(zipData)),
					Header:     make(http.Header),
					Request:    finalReq,
				}, nil
			})
			code, stdout, stderr := runTest(
				[]string{"catalog", "install", "datapan-registry", "--url", "https://mirror.example.test/download.zip", "--json"},
				nil,
				client,
			)
			if tc.wantBlock {
				if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
					t.Fatalf("expected legacy_github_release_blocked: code=%d stdout=%s stderr=%s", code, stdout, stderr)
				}
				if _, err := os.Stat(defaultRegistryPath); !os.IsNotExist(err) {
					t.Fatalf("blocked post-response redirect should not write registry: %v", err)
				}
			} else {
				if code != exitOK || stderr != "" || strings.Contains(stdout, "legacy_source_warning") {
					t.Fatalf("expected non-StatPan objects.githubusercontent.com redirect to succeed cleanly: code=%d stdout=%s stderr=%s", code, stdout, stderr)
				}
			}
		})
	}
}

func TestDirectURLCombinedWithLegacyReleaseURLOrWhitespaceURLBlocked(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{
			name: "direct url plus legacy release-url blocked",
			args: []string{"catalog", "install", "datapan-registry", "--url", "https://example.test/direct.zip", "--release-url", defaultDatapanRegistryGitHubReleaseAPI, "--json"},
		},
		{
			name: "whitespace url plus legacy release-url blocked",
			args: []string{"catalog", "install", "datapan-registry", "--url", "   ", "--release-url", defaultDatapanRegistryGitHubReleaseAPI, "--json"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Fatalf("must block before network call, got %s", req.URL)
				return nil, nil
			})
			code, stdout, stderr := runTest(tc.args, nil, client)
			if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
				t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
			}
			if _, err := os.Stat(defaultRegistryInstallProvenancePath); !os.IsNotExist(err) {
				t.Fatalf("blocked install should not write provenance: %v", err)
			}
		})
	}
}

func TestOptInRedirectToLegacySourcePropagatesWarningAndProvenanceToStatusAndDoctor(t *testing.T) {
	registry := `[{"id":"303","title":"리다이렉트 opt-in API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)

	t.Run("direct url redirect to legacy asset propagates warning and stale provenance", func(t *testing.T) {
		t.Chdir(t.TempDir())
		legacyFinal, err := url.Parse("https://objects.githubusercontent.com/github-production-release-asset-2e65be/123/456?response-content-disposition=attachment%3B%20filename%3Ddatapan-registry-v2026.07.15.zip")
		if err != nil {
			t.Fatal(err)
		}
		client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			finalReq := req.Clone(req.Context())
			finalReq.URL = legacyFinal
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
				Request:    finalReq,
			}, nil
		})
		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--url", "https://mirror.example.test/download.zip", "--allow-legacy-github-release", "--json"},
			nil,
			client,
		)
		if code != exitOK || stderr != "" {
			t.Fatalf("install failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, `"legacy_source_warning"`) {
			t.Fatalf("expected legacy_source_warning for redirected opt-in install: %s", stdout)
		}
		provenance, err := readRegistryInstallProvenance(defaultRegistryInstallProvenancePath)
		if err != nil {
			t.Fatal(err)
		}
		if provenance.AssetURL != sanitizeLegacyReleaseURL(legacyFinal.String()) {
			t.Fatalf("expected sanitized redirected legacy asset URL in provenance, got %q", provenance.AssetURL)
		}

		noNet := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			t.Fatalf("status/doctor must detect legacy provenance without network call: %s", req.URL)
			return nil, nil
		})
		for _, cmd := range []string{"status", "doctor"} {
			code, out, errOut := runTest([]string{cmd, "--json"}, nil, noNet)
			if code != exitOK || errOut != "" {
				t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
			}
			var payload struct {
				RegistryRelease registryReleaseStatus `json:"registry_release"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("decode %s JSON: %v\n%s", cmd, err, out)
			}
			rr := payload.RegistryRelease
			if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
				t.Fatalf("%s did not flag redirected legacy provenance as stale: %#v", cmd, rr)
			}
		}
	})

	t.Run("release-url redirect to legacy github api propagates warning and stale provenance", func(t *testing.T) {
		t.Chdir(t.TempDir())
		legacyAPI, err := url.Parse(defaultDatapanRegistryGitHubReleaseAPI)
		if err != nil {
			t.Fatal(err)
		}
		client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://mirror.example.test/release.json":
				finalReq := req.Clone(req.Context())
				finalReq.URL = legacyAPI
				return &http.Response{
					StatusCode: 200,
					Body: io.NopCloser(strings.NewReader(`{
						"tag_name": "vcustom",
						"assets": [{"name": "datapan-registry.zip", "browser_download_url": "https://mirror.example.test/asset.zip"}]
					}`)),
					Header:  make(http.Header),
					Request: finalReq,
				}, nil
			case "https://mirror.example.test/asset.zip":
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(bytes.NewReader(zipData)),
					Header:     make(http.Header),
				}, nil
			default:
				t.Fatalf("unexpected URL: %s", req.URL)
				return nil, nil
			}
		})
		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--release-url", "https://mirror.example.test/release.json", "--allow-legacy-github-release", "--json"},
			nil,
			client,
		)
		if code != exitOK || stderr != "" {
			t.Fatalf("install failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, `"legacy_source_warning"`) {
			t.Fatalf("expected legacy_source_warning for redirected release-url opt-in install: %s", stdout)
		}
		provenance, err := readRegistryInstallProvenance(defaultRegistryInstallProvenancePath)
		if err != nil {
			t.Fatal(err)
		}
		if provenance.ReleaseAPIURL != defaultDatapanRegistryGitHubReleaseAPI {
			t.Fatalf("expected redirected legacy ReleaseAPIURL in provenance, got %q", provenance.ReleaseAPIURL)
		}

		noNet := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			t.Fatalf("status/doctor must detect legacy provenance without querying mirror: %s", req.URL)
			return nil, nil
		})
		for _, cmd := range []string{"status", "doctor"} {
			code, out, errOut := runTest([]string{cmd, "--json"}, nil, noNet)
			if code != exitOK || errOut != "" {
				t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
			}
			var payload struct {
				RegistryRelease registryReleaseStatus `json:"registry_release"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("decode %s JSON: %v\n%s", cmd, err, out)
			}
			rr := payload.RegistryRelease
			if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
				t.Fatalf("%s reported redirected legacy release as current/non-legacy: %#v", cmd, rr)
			}
		}
	})

	t.Run("huggingface manifest redirect to legacy source blocks by default and preserves warning and provenance on opt-in", func(t *testing.T) {
		revision := strings.Repeat("b", 40)
		registrySHA := fmt.Sprintf("%x", sha256.Sum256([]byte(registry)))
		manifestURL := huggingFaceResolveURL(datapanRegistryHFDatasetID, revision, datapanRegistryHFManifestPath)
		registryURL := huggingFaceResolveURL(datapanRegistryHFDatasetID, revision, datapanRegistryHFRegistryPath)
		legacyManifestRedirect, err := url.Parse("https://github.com/StatPan/datapan-registry/releases/download/v2026.07.15/registry-shards.json")
		if err != nil {
			t.Fatal(err)
		}

		makeClient := func() HTTPClient {
			return roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.String() {
				case defaultDatapanRegistryReleaseAPI:
					return &http.Response{
						StatusCode: 200,
						Body: io.NopCloser(strings.NewReader(fmt.Sprintf(
							`{"id":%q,"sha":%q,"siblings":[{"rfilename":%q},{"rfilename":%q}]}`,
							datapanRegistryHFDatasetID, revision, datapanRegistryHFManifestPath, datapanRegistryHFRegistryPath,
						))),
						Header: make(http.Header),
					}, nil
				case manifestURL:
					finalReq := req.Clone(req.Context())
					finalReq.URL = legacyManifestRedirect
					return &http.Response{
						StatusCode: 200,
						Body: io.NopCloser(strings.NewReader(fmt.Sprintf(
							`{"schema_version":"datapan.registry-shards.v1","source_registry_sha256":%q}`,
							registrySHA,
						))),
						Header:  make(http.Header),
						Request: finalReq,
					}, nil
				case registryURL:
					return &http.Response{
						StatusCode: 200,
						Body:       io.NopCloser(strings.NewReader(registry)),
						Header:     make(http.Header),
					}, nil
				default:
					t.Fatalf("unexpected URL: %s", req.URL)
					return nil, nil
				}
			})
		}

		// Default install must fail closed.
		t.Chdir(t.TempDir())
		code, stdout, stderr := runTest([]string{"catalog", "install", "datapan-registry", "--json"}, nil, makeClient())
		if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
			t.Fatalf("expected default HF manifest legacy redirect to fail closed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}

		// Opt-in install must emit warning, record legacy provenance, and be flagged stale by status/doctor.
		t.Chdir(t.TempDir())
		code, stdout, stderr = runTest([]string{"catalog", "install", "datapan-registry", "--allow-legacy-github-release", "--json"}, nil, makeClient())
		if code != exitOK || stderr != "" {
			t.Fatalf("opt-in HF manifest redirect install failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, `"legacy_source_warning"`) {
			t.Fatalf("expected legacy_source_warning on opt-in HF manifest redirect: %s", stdout)
		}
		provenance, err := readRegistryInstallProvenance(defaultRegistryInstallProvenancePath)
		if err != nil {
			t.Fatal(err)
		}
		if !isLegacyDatapanRegistryProvenance(provenance) {
			t.Fatalf("expected redirected HF manifest legacy URL recorded in provenance: %#v", provenance)
		}

		noNet := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			t.Fatalf("status/doctor must flag legacy HF-redirect provenance without network call: %s", req.URL)
			return nil, nil
		})
		for _, cmd := range []string{"status", "doctor"} {
			code, out, errOut := runTest([]string{cmd, "--json"}, nil, noNet)
			if code != exitOK || errOut != "" {
				t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
			}
			var payload struct {
				RegistryRelease registryReleaseStatus `json:"registry_release"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("decode %s JSON: %v\n%s", cmd, err, out)
			}
			rr := payload.RegistryRelease
			if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
				t.Fatalf("%s reported legacy HF-redirect install as current/non-legacy: %#v", cmd, rr)
			}
		}
	})
}

func TestSignedLegacyRedirectURLCredentialsRedactedInErrorsAndProvenance(t *testing.T) {
	registry := `[{"id":"304","title":"서명 URL 리다이렉트 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	const secretSig = "SUPER_SECRET_PRESIGNED_SIGNATURE_TOKEN_98765"
	signedLegacyURL := "https://objects.githubusercontent.com/github-production-release-asset-2e65be/123/456?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=" + secretSig + "&X-Amz-Security-Token=SECRET_SESSION&response-content-disposition=attachment%3B%20filename%3Ddatapan-registry-v2026.07.15.zip"
	parsedSigned, err := url.Parse(signedLegacyURL)
	if err != nil {
		t.Fatal(err)
	}

	makeClient := func() HTTPClient {
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			finalReq := req.Clone(req.Context())
			finalReq.URL = parsedSigned
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
				Request:    finalReq,
			}, nil
		})
	}

	t.Run("blocked error redacts presigned query credentials", func(t *testing.T) {
		t.Chdir(t.TempDir())
		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--url", "https://mirror.example.test/download.zip", "--json"},
			nil,
			makeClient(),
		)
		if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
			t.Fatalf("expected legacy_github_release_blocked: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if strings.Contains(stdout, secretSig) || strings.Contains(stdout, "SECRET_SESSION") || strings.Contains(stdout, "X-Amz-Signature") {
			t.Fatalf("blocked error leaked signed URL query credentials: %s", stdout)
		}
	})

	t.Run("opt-in provenance redacts presigned query credentials while remaining legacy-detectable", func(t *testing.T) {
		t.Chdir(t.TempDir())
		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--url", "https://mirror.example.test/download.zip", "--allow-legacy-github-release", "--json"},
			nil,
			makeClient(),
		)
		if code != exitOK || stderr != "" {
			t.Fatalf("opt-in install failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if strings.Contains(stdout, secretSig) || strings.Contains(stdout, "SECRET_SESSION") || strings.Contains(stdout, "X-Amz-Signature") {
			t.Fatalf("opt-in JSON output leaked signed URL query credentials: %s", stdout)
		}
		rawProv, err := os.ReadFile(defaultRegistryInstallProvenancePath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(rawProv), secretSig) || strings.Contains(string(rawProv), "SECRET_SESSION") || strings.Contains(string(rawProv), "X-Amz-Signature") {
			t.Fatalf("provenance file leaked signed URL query credentials: %s", string(rawProv))
		}
		provenance, err := readRegistryInstallProvenance(defaultRegistryInstallProvenancePath)
		if err != nil {
			t.Fatal(err)
		}
		if !isLegacyDatapanRegistryProvenance(provenance) {
			t.Fatalf("sanitized provenance must remain recognized as legacy: %#v", provenance)
		}
	})
}

func TestNonStatPanCustomGitHubReleaseWithDatedV202607TagRemainsAllowed(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"305","title":"외부 저장소 날짜 태그 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://api.github.com/repos/example-org/custom-registry/releases/tags/v2026.07.01",
			"https://api.github.com/repos/example-org/custom-registry/releases/latest":
			return &http.Response{
				StatusCode: 200,
				Body: io.NopCloser(strings.NewReader(`{
					"tag_name": "v2026.07.01",
					"assets": [{"name": "custom-registry-v2026.07.01.zip", "browser_download_url": "https://example.test/custom-20260701.zip"}]
				}`)),
				Header: make(http.Header),
			}, nil
		case "https://example.test/custom-20260701.zip":
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
			}, nil
		default:
			t.Fatalf("unexpected URL: %s", req.URL)
			return nil, nil
		}
	})
	code, stdout, stderr := runTest(
		[]string{"catalog", "install", "datapan-registry", "--release-url", "https://github.com/example-org/custom-registry/releases/tag/v2026.07.01", "--json"},
		nil,
		client,
	)
	if code != exitOK || stderr != "" || strings.Contains(stdout, "legacy_source_warning") {
		t.Fatalf("non-StatPan custom GitHub release tagged v2026.07.01 should succeed without warning: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	code, statusOut, statusErr := runTest([]string{"status", "--json"}, nil, client)
	if code != exitOK || statusErr != "" {
		t.Fatalf("status failed for non-StatPan v2026.07.01 release: code=%d stdout=%s stderr=%s", code, statusOut, statusErr)
	}
	var payload struct {
		RegistryRelease registryReleaseStatus `json:"registry_release"`
	}
	if err := json.Unmarshal([]byte(statusOut), &payload); err != nil {
		t.Fatalf("decode status JSON: %v\n%s", err, statusOut)
	}
	rr := payload.RegistryRelease
	if rr.LegacySource || rr.Current == nil || !*rr.Current || rr.Stale == nil || *rr.Stale {
		t.Fatalf("non-StatPan custom GitHub release v2026.07.01 should report current without legacy_source: %#v", rr)
	}
}

func TestReleaseAssetsRSCDParamPreservedWhileSASRedactedAndStatusDetectsLegacy(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"306","title":"RSCD CDN API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	const sasSecret = "AZURE_SAS_SECRET_SIG_424242"
	cdnURL := "https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/123/456?rscd=attachment%3B%20filename%3Ddatapan-registry-v2026.07.15.zip&sig=" + sasSecret + "&se=2026-12-28T07:00:00Z"
	parsedCDN, err := url.Parse(cdnURL)
	if err != nil {
		t.Fatal(err)
	}
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		finalReq := req.Clone(req.Context())
		finalReq.URL = parsedCDN
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(bytes.NewReader(zipData)),
			Header:     make(http.Header),
			Request:    finalReq,
		}, nil
	})
	code, stdout, stderr := runTest(
		[]string{"catalog", "install", "datapan-registry", "--url", "https://mirror.example.test/download.zip", "--allow-legacy-github-release", "--json"},
		nil,
		client,
	)
	if code != exitOK || stderr != "" || !strings.Contains(stdout, `"legacy_source_warning"`) {
		t.Fatalf("opt-in rscd redirect failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	rawProv, err := os.ReadFile(defaultRegistryInstallProvenancePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawProv), sasSecret) || strings.Contains(string(rawProv), "sig=") {
		t.Fatalf("provenance leaked SAS signature: %s", string(rawProv))
	}
	if !strings.Contains(string(rawProv), "rscd=") {
		t.Fatalf("provenance dropped rscd filename parameter: %s", string(rawProv))
	}
	noNet := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("status/doctor must detect legacy rscd provenance without network call: %s", req.URL)
		return nil, nil
	})
	for _, cmd := range []string{"status", "doctor"} {
		code, out, errOut := runTest([]string{cmd, "--json"}, nil, noNet)
		if code != exitOK || errOut != "" {
			t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
		}
		var payload struct {
			RegistryRelease registryReleaseStatus `json:"registry_release"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("decode %s JSON: %v\n%s", cmd, err, out)
		}
		rr := payload.RegistryRelease
		if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
			t.Fatalf("%s failed to preserve legacy detection for rscd provenance: %#v", cmd, rr)
		}
	}
}

func TestNonStatPanCustomGitHubReleaseRedirectingToCDNWithSameFilenameRemainsAllowed(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"307","title":"외부 저장소 동일 파일명 CDN API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	cdnFinal, err := url.Parse("https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/999999/12345?rscd=attachment%3B%20filename%3Ddatapan-registry-v2026.07.01.zip")
	if err != nil {
		t.Fatal(err)
	}
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://api.github.com/repos/example-org/custom-registry/releases/tags/v2026.07.01",
			"https://api.github.com/repos/example-org/custom-registry/releases/latest":
			return &http.Response{
				StatusCode: 200,
				Body: io.NopCloser(strings.NewReader(`{
					"tag_name": "v2026.07.01",
					"assets": [{"name": "datapan-registry-v2026.07.01.zip", "browser_download_url": "https://github.com/example-org/custom-registry/releases/download/v2026.07.01/datapan-registry-v2026.07.01.zip"}]
				}`)),
				Header: make(http.Header),
			}, nil
		case "https://github.com/example-org/custom-registry/releases/download/v2026.07.01/datapan-registry-v2026.07.01.zip":
			finalReq := req.Clone(req.Context())
			finalReq.URL = cdnFinal
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
				Request:    finalReq,
			}, nil
		default:
			t.Fatalf("unexpected URL: %s", req.URL)
			return nil, nil
		}
	})
	code, stdout, stderr := runTest(
		[]string{"catalog", "install", "datapan-registry", "--release-url", "https://github.com/example-org/custom-registry/releases/tag/v2026.07.01", "--json"},
		nil,
		client,
	)
	if code != exitOK || stderr != "" || strings.Contains(stdout, "legacy_source_warning") {
		t.Fatalf("non-StatPan custom GitHub release redirecting to CDN with same filename must succeed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	code, statusOut, statusErr := runTest([]string{"status", "--json"}, nil, client)
	if code != exitOK || statusErr != "" {
		t.Fatalf("status failed for non-StatPan custom release: code=%d stdout=%s stderr=%s", code, statusOut, statusErr)
	}
	var payload struct {
		RegistryRelease registryReleaseStatus `json:"registry_release"`
	}
	if err := json.Unmarshal([]byte(statusOut), &payload); err != nil {
		t.Fatalf("decode status JSON: %v\n%s", err, statusOut)
	}
	rr := payload.RegistryRelease
	if rr.LegacySource || rr.Current == nil || !*rr.Current || rr.Stale == nil || *rr.Stale {
		t.Fatalf("non-StatPan custom GitHub release should report current without legacy_source: %#v", rr)
	}
}

func TestCDNLegacyRedirectInReleaseAPIURLDetectedAsStaleInStatusAndDoctor(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"308","title":"CDN ReleaseAPIURL 리다이렉트 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	cdnReleaseMeta, err := url.Parse("https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/123/789?rscd=attachment%3B%20filename%3Ddatapan-registry-v2026.07.15.json&sig=SECRET_SAS")
	if err != nil {
		t.Fatal(err)
	}
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://mirror.example.test/release.json":
			finalReq := req.Clone(req.Context())
			finalReq.URL = cdnReleaseMeta
			return &http.Response{
				StatusCode: 200,
				Body: io.NopCloser(strings.NewReader(`{
					"tag_name": "vcustom",
					"assets": [{"name": "custom-mirror.zip", "browser_download_url": "https://mirror.example.test/asset.zip"}]
				}`)),
				Header:  make(http.Header),
				Request: finalReq,
			}, nil
		case "https://mirror.example.test/asset.zip":
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
			}, nil
		default:
			t.Fatalf("unexpected URL: %s", req.URL)
			return nil, nil
		}
	})
	code, stdout, stderr := runTest(
		[]string{"catalog", "install", "datapan-registry", "--release-url", "https://mirror.example.test/release.json", "--allow-legacy-github-release", "--json"},
		nil,
		client,
	)
	if code != exitOK || stderr != "" || !strings.Contains(stdout, `"legacy_source_warning"`) {
		t.Fatalf("opt-in CDN release-url redirect failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	provenance, err := readRegistryInstallProvenance(defaultRegistryInstallProvenancePath)
	if err != nil {
		t.Fatal(err)
	}
	if !isLegacyDatapanRegistryGitHubReleaseURL(provenance.ReleaseAPIURL) || strings.Contains(provenance.ReleaseAPIURL, "SECRET_SAS") {
		t.Fatalf("expected sanitized legacy CDN ReleaseAPIURL in provenance, got %q", provenance.ReleaseAPIURL)
	}
	noNet := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("status/doctor must detect legacy CDN ReleaseAPIURL without network call: %s", req.URL)
		return nil, nil
	})
	for _, cmd := range []string{"status", "doctor"} {
		code, out, errOut := runTest([]string{cmd, "--json"}, nil, noNet)
		if code != exitOK || errOut != "" {
			t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
		}
		var payload struct {
			RegistryRelease registryReleaseStatus `json:"registry_release"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("decode %s JSON: %v\n%s", cmd, err, out)
		}
		rr := payload.RegistryRelease
		if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
			t.Fatalf("%s failed to detect CDN legacy ReleaseAPIURL provenance: %#v", cmd, rr)
		}
	}
}

func TestDirectURLRedirectToLegacyCDNBlockedEvenWithNonStatPanReleaseURLFlag(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"309","title":"직접 URL + 비-StatPan release-url API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	legacyCDN, err := url.Parse("https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/123/456?rscd=attachment%3B%20filename%3Ddatapan-registry-v2026.07.15.zip")
	if err != nil {
		t.Fatal(err)
	}
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		finalReq := req.Clone(req.Context())
		finalReq.URL = legacyCDN
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(bytes.NewReader(zipData)),
			Header:     make(http.Header),
			Request:    finalReq,
		}, nil
	})
	code, stdout, stderr := runTest(
		[]string{
			"catalog", "install", "datapan-registry",
			"--url", "https://mirror.example.test/download.zip",
			"--release-url", "https://github.com/example-org/custom-registry/releases/latest",
			"--json",
		},
		nil,
		client,
	)
	if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
		t.Fatalf("unused non-StatPan --release-url must not bypass direct --url legacy CDN guard: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if _, err := os.Stat(defaultRegistryPath); !os.IsNotExist(err) {
		t.Fatalf("blocked install should not write registry: %v", err)
	}
}

func TestLegacyInstallWithCustomGitHubAssetURLRemainsStaleInStatusAndDoctor(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"310","title":"레거시 + 커스텀 GitHub 자산 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://mirror.example.test/release.json":
			return &http.Response{
				StatusCode: 200,
				Body: io.NopCloser(strings.NewReader(`{
					"html_url": "https://github.com/StatPan/datapan-registry/releases/tag/v2026.07.15",
					"tag_name": "v2026.07.15",
					"assets": [{"name": "datapan-registry-v2026.07.15.zip", "browser_download_url": "https://github.com/example-org/custom-mirror/releases/download/v1/asset.zip"}]
				}`)),
				Header: make(http.Header),
			}, nil
		case "https://github.com/example-org/custom-mirror/releases/download/v1/asset.zip":
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
			}, nil
		default:
			t.Fatalf("unexpected URL: %s", req.URL)
			return nil, nil
		}
	})
	code, stdout, stderr := runTest(
		[]string{"catalog", "install", "datapan-registry", "--release-url", "https://mirror.example.test/release.json", "--allow-legacy-github-release", "--json"},
		nil,
		client,
	)
	if code != exitOK || stderr != "" || !strings.Contains(stdout, `"legacy_source_warning"`) {
		t.Fatalf("opt-in legacy install with custom GitHub asset failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	noNet := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("status/doctor must keep legacy classification without network call: %s", req.URL)
		return nil, nil
	})
	for _, cmd := range []string{"status", "doctor"} {
		code, out, errOut := runTest([]string{cmd, "--json"}, nil, noNet)
		if code != exitOK || errOut != "" {
			t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
		}
		var payload struct {
			RegistryRelease registryReleaseStatus `json:"registry_release"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("decode %s JSON: %v\n%s", cmd, err, out)
		}
		rr := payload.RegistryRelease
		if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
			t.Fatalf("%s lost legacy classification when AssetURL was custom GitHub: %#v", cmd, rr)
		}
	}
}

func TestLegacyDatapanRegistrySnapshotZipOnGitHubCDNBlockedAndOptInValidatesProvenanceSchema(t *testing.T) {
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "schemas", "datapan.registry-install.v1.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	schema, err := compiler.Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile registry-install schema: %v", err)
	}

	registry := `[{"id":"311","title":"공식 스냅샷 파일명 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	cdnSnapshotURL, err := url.Parse("https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/123/456?rscd=attachment%3B%20filename%3Ddatapan-registry-snapshot.zip&sig=SECRET_SIG")
	if err != nil {
		t.Fatal(err)
	}
	makeClient := func() HTTPClient {
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			finalReq := req.Clone(req.Context())
			finalReq.URL = cdnSnapshotURL
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
				Request:    finalReq,
			}, nil
		})
	}

	t.Run("default blocks datapan-registry-snapshot.zip on GitHub CDN", func(t *testing.T) {
		t.Chdir(t.TempDir())
		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--url", "https://mirror.example.test/download.zip", "--json"},
			nil,
			makeClient(),
		)
		if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
			t.Fatalf("expected datapan-registry-snapshot.zip on CDN to be blocked: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
	})

	t.Run("opt-in provenance validates strictly against datapan.registry-install.v1 schema", func(t *testing.T) {
		t.Chdir(t.TempDir())
		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--url", "https://mirror.example.test/download.zip", "--allow-legacy-github-release", "--json"},
			nil,
			makeClient(),
		)
		if code != exitOK || stderr != "" || !strings.Contains(stdout, `"legacy_source_warning"`) {
			t.Fatalf("opt-in snapshot.zip install failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		rawProv, err := os.ReadFile(defaultRegistryInstallProvenancePath)
		if err != nil {
			t.Fatal(err)
		}
		var doc any
		if err := json.Unmarshal(rawProv, &doc); err != nil {
			t.Fatalf("decode provenance: %v", err)
		}
		if err := schema.Validate(doc); err != nil {
			t.Fatalf("provenance violates datapan.registry-install.v1.schema.json: %v\n%s", err, string(rawProv))
		}
		noNet := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			t.Fatalf("status must detect legacy snapshot.zip provenance without network: %s", req.URL)
			return nil, nil
		})
		code, statusOut, statusErr := runTest([]string{"status", "--json"}, nil, noNet)
		if code != exitOK || statusErr != "" {
			t.Fatalf("status failed: code=%d stdout=%s stderr=%s", code, statusOut, statusErr)
		}
		var payload struct {
			RegistryRelease registryReleaseStatus `json:"registry_release"`
		}
		if err := json.Unmarshal([]byte(statusOut), &payload); err != nil {
			t.Fatalf("decode status JSON: %v", err)
		}
		rr := payload.RegistryRelease
		if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
			t.Fatalf("status did not detect legacy snapshot.zip provenance: %#v", rr)
		}
	})
}

func TestRedirectedNonStatPanGitHubReleaseWithDatedTagRemainsAllowed(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"312","title":"리다이렉트 비-StatPan 날짜 태그 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	nonStatPanAPI, err := url.Parse("https://api.github.com/repos/example-org/custom-registry/releases/latest")
	if err != nil {
		t.Fatal(err)
	}
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://mirror.example.test/latest",
			"https://api.github.com/repos/example-org/custom-registry/releases/latest":
			finalReq := req.Clone(req.Context())
			finalReq.URL = nonStatPanAPI
			return &http.Response{
				StatusCode: 200,
				Body: io.NopCloser(strings.NewReader(`{
					"tag_name": "v2026.07.01",
					"assets": [{"name": "custom-registry-v2026.07.01.zip", "browser_download_url": "https://example.test/custom-redirected.zip"}]
				}`)),
				Header:  make(http.Header),
				Request: finalReq,
			}, nil
		case "https://example.test/custom-redirected.zip":
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
			}, nil
		default:
			t.Fatalf("unexpected URL: %s", req.URL)
			return nil, nil
		}
	})
	code, stdout, stderr := runTest(
		[]string{"catalog", "install", "datapan-registry", "--release-url", "https://mirror.example.test/latest", "--json"},
		nil,
		client,
	)
	if code != exitOK || stderr != "" || strings.Contains(stdout, "legacy_source_warning") {
		t.Fatalf("redirected non-StatPan GitHub release with dated tag must succeed cleanly: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	code, statusOut, statusErr := runTest([]string{"status", "--json"}, nil, client)
	if code != exitOK || statusErr != "" {
		t.Fatalf("status failed for redirected non-StatPan release: code=%d stdout=%s stderr=%s", code, statusOut, statusErr)
	}
	var payload struct {
		RegistryRelease registryReleaseStatus `json:"registry_release"`
	}
	if err := json.Unmarshal([]byte(statusOut), &payload); err != nil {
		t.Fatalf("decode status JSON: %v", err)
	}
	rr := payload.RegistryRelease
	if rr.LegacySource || rr.Current == nil || !*rr.Current || rr.Stale == nil || *rr.Stale {
		t.Fatalf("redirected non-StatPan GitHub release should report current without legacy_source: %#v", rr)
	}
}

func TestNonStatPanGitHubReleaseWithDirectCDNSnapshotZipAssetRemainsAllowed(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"313","title":"비-StatPan 직접 CDN 스냅샷 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	cdnAssetURL := "https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/999999/12345?rscd=attachment%3B%20filename%3Ddatapan-registry-snapshot.zip"
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://api.github.com/repos/example-org/custom-registry/releases/tags/v2026.07.01",
			"https://api.github.com/repos/example-org/custom-registry/releases/latest":
			return &http.Response{
				StatusCode: 200,
				Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{
					"tag_name": "v2026.07.01",
					"assets": [{"name": "datapan-registry-snapshot.zip", "browser_download_url": %q}]
				}`, cdnAssetURL))),
				Header: make(http.Header),
			}, nil
		case cdnAssetURL:
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
			}, nil
		default:
			t.Fatalf("unexpected URL: %s", req.URL)
			return nil, nil
		}
	})
	code, stdout, stderr := runTest(
		[]string{"catalog", "install", "datapan-registry", "--release-url", "https://github.com/example-org/custom-registry/releases/tag/v2026.07.01", "--json"},
		nil,
		client,
	)
	if code != exitOK || stderr != "" || strings.Contains(stdout, "legacy_source_warning") {
		t.Fatalf("non-StatPan GitHub release with direct CDN datapan-registry-snapshot.zip must succeed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	code, statusOut, statusErr := runTest([]string{"status", "--json"}, nil, client)
	if code != exitOK || statusErr != "" {
		t.Fatalf("status failed for non-StatPan direct CDN asset release: code=%d stdout=%s stderr=%s", code, statusOut, statusErr)
	}
	var payload struct {
		RegistryRelease registryReleaseStatus `json:"registry_release"`
	}
	if err := json.Unmarshal([]byte(statusOut), &payload); err != nil {
		t.Fatalf("decode status JSON: %v", err)
	}
	rr := payload.RegistryRelease
	if rr.LegacySource || rr.Current == nil || !*rr.Current || rr.Stale == nil || *rr.Stale {
		t.Fatalf("non-StatPan GitHub release with direct CDN asset should report current without legacy_source: %#v", rr)
	}
}

func TestLegacyMetadataIdentityURLAndHTMLURLBlockedAndOptInPreservesProvenance(t *testing.T) {
	registry := `[{"id":"314","title":"메타데이터 출처 식별 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)

	makeClient := func(assetDownloaded *bool) HTTPClient {
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://mirror.example.test/release.json":
				return &http.Response{
					StatusCode: 200,
					Body: io.NopCloser(strings.NewReader(`{
						"url": "https://api.github.com/repos/StatPan/datapan-registry/releases/123456",
						"html_url": "https://github.com/StatPan/datapan-registry/releases/tag/vcustom",
						"tag_name": "vcustom",
						"assets": [{"name": "custom-mirror.zip", "browser_download_url": "https://mirror.example.test/asset.zip"}]
					}`)),
					Header: make(http.Header),
				}, nil
			case "https://mirror.example.test/asset.zip":
				*assetDownloaded = true
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(bytes.NewReader(zipData)),
					Header:     make(http.Header),
				}, nil
			default:
				t.Fatalf("unexpected URL: %s", req.URL)
				return nil, nil
			}
		})
	}

	t.Run("default blocks legacy metadata identity before downloading asset", func(t *testing.T) {
		t.Chdir(t.TempDir())
		assetDownloaded := false
		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--release-url", "https://mirror.example.test/release.json", "--json"},
			nil,
			makeClient(&assetDownloaded),
		)
		if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
			t.Fatalf("expected legacy metadata identity to fail closed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if assetDownloaded {
			t.Fatal("asset must not be downloaded when release metadata identifies StatPan/datapan-registry")
		}
	})

	t.Run("opt-in emits warning, persists legacy identity in provenance, and status/doctor flag stale", func(t *testing.T) {
		t.Chdir(t.TempDir())
		assetDownloaded := false
		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--release-url", "https://mirror.example.test/release.json", "--allow-legacy-github-release", "--json"},
			nil,
			makeClient(&assetDownloaded),
		)
		if code != exitOK || stderr != "" || !assetDownloaded || !strings.Contains(stdout, `"legacy_source_warning"`) {
			t.Fatalf("opt-in install failed: code=%d assetDownloaded=%t stdout=%s stderr=%s", code, assetDownloaded, stdout, stderr)
		}
		provenance, err := readRegistryInstallProvenance(defaultRegistryInstallProvenancePath)
		if err != nil {
			t.Fatal(err)
		}
		if !isExplicitStatPanGitHubReleaseURL(provenance.ReleaseAPIURL) {
			t.Fatalf("expected legacy metadata URL recorded in provenance.ReleaseAPIURL, got %q", provenance.ReleaseAPIURL)
		}
		noNet := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			t.Fatalf("status/doctor must flag legacy metadata provenance without network call: %s", req.URL)
			return nil, nil
		})
		for _, cmd := range []string{"status", "doctor"} {
			code, out, errOut := runTest([]string{cmd, "--json"}, nil, noNet)
			if code != exitOK || errOut != "" {
				t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
			}
			var payload struct {
				RegistryRelease registryReleaseStatus `json:"registry_release"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("decode %s JSON: %v", cmd, err)
			}
			rr := payload.RegistryRelease
			if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
				t.Fatalf("%s failed to flag legacy metadata provenance as stale: %#v", cmd, rr)
			}
		}
	})
}

func TestMirroredNonStatPanGitHubReleaseWithDatedTagRemainsAllowedAndCurrent(t *testing.T) {
	schemaPath, err := filepath.Abs(filepath.Join("..", "..", "schemas", "datapan.registry-install.v1.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	schema, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatalf("compile registry-install schema: %v", err)
	}
	t.Chdir(t.TempDir())
	registry := `[{"id":"315","title":"미러 비-StatPan 날짜 태그 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://mirror.example.test/custom-release.json",
			"https://api.github.com/repos/example-org/custom-registry/releases/latest":
			return &http.Response{
				StatusCode: 200,
				Body: io.NopCloser(strings.NewReader(`{
					"url": "https://api.github.com/repos/example-org/custom-registry/releases/98765",
					"html_url": "https://github.com/example-org/custom-registry/releases/tag/v2026.07.01",
					"tag_name": "v2026.07.01",
					"assets": [{"name": "custom-registry-v2026.07.01.zip", "browser_download_url": "https://github.com/example-org/custom-registry/releases/download/v2026.07.01/custom-registry-v2026.07.01.zip"}]
				}`)),
				Header: make(http.Header),
			}, nil
		case "https://github.com/example-org/custom-registry/releases/download/v2026.07.01/custom-registry-v2026.07.01.zip":
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
			}, nil
		default:
			t.Fatalf("unexpected URL: %s", req.URL)
			return nil, nil
		}
	})
	code, stdout, stderr := runTest(
		[]string{"catalog", "install", "datapan-registry", "--release-url", "https://mirror.example.test/custom-release.json", "--json"},
		nil,
		client,
	)
	if code != exitOK || stderr != "" || strings.Contains(stdout, "legacy_source_warning") {
		t.Fatalf("mirrored non-StatPan GitHub release with dated tag must succeed cleanly: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	for _, cmd := range []string{"status", "doctor"} {
		code, out, errOut := runTest([]string{cmd, "--json"}, nil, client)
		if code != exitOK || errOut != "" {
			t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
		}
		var payload struct {
			RegistryRelease registryReleaseStatus `json:"registry_release"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("decode %s JSON: %v", cmd, err)
		}
		rr := payload.RegistryRelease
		if rr.LegacySource || rr.Current == nil || !*rr.Current || rr.Stale == nil || *rr.Stale {
			t.Fatalf("%s falsely flagged mirrored non-StatPan custom release as legacy/stale: %#v", cmd, rr)
		}
	}

	t.Run("mirrored non-StatPan release with CDN snapshot asset preserves mirror URL, pin_mode latest, and repo identity", func(t *testing.T) {
		t.Chdir(t.TempDir())

		cdnAssetURL := "https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/999999/12345?rscd=attachment%3B%20filename%3Ddatapan-registry-snapshot.zip"
		mirrorTag := "v2026.07.01"
		mirrorCDNClient := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://mirror.example.test/custom-release.json":
				return &http.Response{
					StatusCode: 200,
					Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{
						"url": "https://api.github.com/repos/example-org/custom-registry/releases/98765",
						"html_url": "https://github.com/example-org/custom-registry/releases/tag/%s",
						"tag_name": %q,
						"assets": [{"name": "datapan-registry-snapshot.zip", "browser_download_url": %q}]
					}`, mirrorTag, mirrorTag, cdnAssetURL))),
					Header: make(http.Header),
				}, nil
			case cdnAssetURL:
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(bytes.NewReader(zipData)),
					Header:     make(http.Header),
				}, nil
			default:
				t.Fatalf("unexpected URL (must keep querying mirror, not rewrite to GitHub): %s", req.URL)
				return nil, nil
			}
		})
		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--release-url", "https://mirror.example.test/custom-release.json", "--json"},
			nil,
			mirrorCDNClient,
		)
		if code != exitOK || stderr != "" || strings.Contains(stdout, "legacy_source_warning") {
			t.Fatalf("mirrored non-StatPan release with CDN asset failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		rawProv, err := os.ReadFile(defaultRegistryInstallProvenancePath)
		if err != nil {
			t.Fatal(err)
		}
		var doc any
		if err := json.Unmarshal(rawProv, &doc); err != nil {
			t.Fatalf("decode provenance: %v", err)
		}
		if err := schema.Validate(doc); err != nil {
			t.Fatalf("provenance violates datapan.registry-install.v1.schema.json: %v\n%s", err, string(rawProv))
		}
		provenance, err := readRegistryInstallProvenance(defaultRegistryInstallProvenancePath)
		if err != nil {
			t.Fatal(err)
		}
		if provenance.ReleaseAPIURL != "https://mirror.example.test/custom-release.json" || provenance.PinMode != "latest" || provenance.DatasetID != "example-org/custom-registry" {
			t.Fatalf("expected mirror URL, pin_mode=latest, and dataset_id=example-org/custom-registry in provenance, got %#v", provenance)
		}
		for _, cmd := range []string{"status", "doctor"} {
			code, out, errOut := runTest([]string{cmd, "--json"}, nil, mirrorCDNClient)
			if code != exitOK || errOut != "" {
				t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
			}
			var payload struct {
				RegistryRelease registryReleaseStatus `json:"registry_release"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("decode %s JSON: %v", cmd, err)
			}
			rr := payload.RegistryRelease
			if rr.LegacySource || rr.Current == nil || !*rr.Current || rr.Stale == nil || *rr.Stale {
				t.Fatalf("%s falsely flagged mirrored non-StatPan CDN release as legacy/stale: %#v", cmd, rr)
			}
		}

		// When the mirror publishes a newer release, status and doctor must detect it from the mirror.
		mirrorTag = "v2026.08.02"
		for _, cmd := range []string{"status", "doctor"} {
			code, out, errOut := runTest([]string{cmd, "--json"}, nil, mirrorCDNClient)
			if code != exitOK || errOut != "" {
				t.Fatalf("%s after mirror update failed: code=%d out=%s err=%s", cmd, code, out, errOut)
			}
			var payload struct {
				RegistryRelease registryReleaseStatus `json:"registry_release"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("decode %s JSON: %v", cmd, err)
			}
			rr := payload.RegistryRelease
			if rr.LegacySource || rr.LatestTag != "v2026.08.02" || rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || rr.Reason != "newer_registry_release_available" {
				t.Fatalf("%s failed to detect newer mirror version v2026.08.02: %#v", cmd, rr)
			}
		}
	})

	t.Run("mirror-installed legacy v2026.07.15 detected offline as stale with zero network calls", func(t *testing.T) {
		t.Chdir(t.TempDir())
		mirrorLegacyClient := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://mirror.example.test/legacy-release.json":
				return &http.Response{
					StatusCode: 200,
					Body: io.NopCloser(strings.NewReader(`{
						"tag_name": "v2026.07.15",
						"assets": [{"name": "datapan-registry-v2026.07.15.zip", "browser_download_url": "https://mirror.example.test/legacy.zip"}]
					}`)),
					Header: make(http.Header),
				}, nil
			case "https://mirror.example.test/legacy.zip":
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(bytes.NewReader(zipData)),
					Header:     make(http.Header),
				}, nil
			default:
				t.Fatalf("unexpected URL: %s", req.URL)
				return nil, nil
			}
		})
		code, stdout, stderr := runTest(
			[]string{"catalog", "install", "datapan-registry", "--release-url", "https://mirror.example.test/legacy-release.json", "--allow-legacy-github-release", "--json"},
			nil,
			mirrorLegacyClient,
		)
		if code != exitOK || stderr != "" || !strings.Contains(stdout, `"legacy_source_warning"`) {
			t.Fatalf("opt-in mirror legacy install failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		offlineClient := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			t.Fatalf("offline status/doctor must detect mirror legacy v2026.07.15 with zero network calls, got %s", req.URL)
			return nil, nil
		})
		for _, cmd := range []string{"status", "doctor"} {
			code, out, errOut := runTest([]string{cmd, "--json"}, nil, offlineClient)
			if code != exitOK || errOut != "" {
				t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
			}
			var payload struct {
				RegistryRelease registryReleaseStatus `json:"registry_release"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("decode %s JSON: %v", cmd, err)
			}
			rr := payload.RegistryRelease
			if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
				t.Fatalf("%s failed offline legacy detection for mirror v2026.07.15: %#v", cmd, rr)
			}
		}
	})
}

func TestHuggingFaceEndpointReturningLegacyTagWithCustomAssetURLPreservesLegacyWarningAndOfflineStatus(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"316","title":"HF 레거시 태그 커스텀 자산 API","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	const customAssetURL = "https://github.com/example-org/custom-mirror/releases/download/v1/asset.zip"
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case defaultDatapanRegistryReleaseAPI:
			return &http.Response{
				StatusCode: 200,
				Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{
					"tag_name": "v2026.07.15",
					"assets": [{"name": "datapan-registry-v2026.07.15.zip", "browser_download_url": %q}]
				}`, customAssetURL))),
				Header: make(http.Header),
			}, nil
		case customAssetURL:
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(zipData)),
				Header:     make(http.Header),
			}, nil
		default:
			t.Fatalf("unexpected URL: %s", req.URL)
			return nil, nil
		}
	})

	// Default install must block.
	code, stdout, stderr := runTest([]string{"catalog", "install", "datapan-registry", "--json"}, nil, client)
	if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
		t.Fatalf("expected HF endpoint returning legacy v2026.07.15 with custom asset URL to be blocked: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}

	// Explicit opt-in install must succeed AND emit legacy_source_warning.
	code, stdout, stderr = runTest([]string{"catalog", "install", "datapan-registry", "--allow-legacy-github-release", "--json"}, nil, client)
	if code != exitOK || stderr != "" || !strings.Contains(stdout, `"legacy_source_warning"`) {
		t.Fatalf("expected opt-in install to succeed with legacy_source_warning: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}

	// Offline status and doctor must report stale/legacy with zero network calls.
	networkCalls := 0
	offlineClient := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		networkCalls++
		return nil, fmt.Errorf("unexpected offline network call to %s", req.URL)
	})
	for _, cmd := range []string{"status", "doctor"} {
		code, out, errOut := runTest([]string{cmd, "--json"}, nil, offlineClient)
		if code != exitOK || errOut != "" {
			t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
		}
		var payload struct {
			RegistryRelease registryReleaseStatus `json:"registry_release"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("decode %s JSON: %v", cmd, err)
		}
		rr := payload.RegistryRelease
		if rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || !rr.LegacySource || rr.Reason != "legacy_github_release_source" {
			t.Fatalf("%s failed offline legacy provenance classification: %#v", cmd, rr)
		}
	}
	if networkCalls != 0 {
		t.Fatalf("expected 0 offline network calls, got %d", networkCalls)
	}
}

type httpRoundTripFunc func(*http.Request) (*http.Response, error)

func (f httpRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestMultiHopRedirectChainThroughNonStatPanGitHubToCDN(t *testing.T) {
	registry := `[{"id":"317","title":"다단계 리다이렉트 비-StatPan 릴리스","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	const mirrorURL = "https://mirror.example.test/latest.zip"
	const customGitHubURL = "https://github.com/example-org/custom-registry/releases/download/v2026.07.01/datapan-registry-snapshot.zip"
	const legacyStatPanURL = "https://github.com/StatPan/datapan-registry/releases/download/v2026.07.15/datapan-registry-snapshot.zip"
	const cdnURL = "https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/999999/12345?rscd=attachment%3B%20filename%3Ddatapan-registry-snapshot.zip"

	t.Run("mirror -> non-StatPan GitHub -> CDN succeeds cleanly without legacy warning", func(t *testing.T) {
		t.Chdir(t.TempDir())
		client := &http.Client{Transport: httpRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			resp := &http.Response{StatusCode: 200, Header: make(http.Header), Request: req, Body: io.NopCloser(bytes.NewReader(zipData))}
			switch req.URL.String() {
			case mirrorURL:
				resp.StatusCode = http.StatusFound
				resp.Header.Set("Location", customGitHubURL)
			case customGitHubURL:
				resp.StatusCode = http.StatusFound
				resp.Header.Set("Location", cdnURL)
			case cdnURL:
			default:
				t.Fatalf("unexpected URL: %s", req.URL)
			}
			return resp, nil
		})}
		code, stdout, stderr := runTest([]string{"catalog", "install", "datapan-registry", "--url", mirrorURL, "--json"}, nil, client)
		if code != exitOK || stderr != "" || strings.Contains(stdout, "legacy_source_warning") {
			t.Fatalf("custom mirror -> non-StatPan GitHub -> CDN chain must succeed cleanly: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
	})

	t.Run("mirror -> non-StatPan GitHub -> StatPan legacy release is still blocked", func(t *testing.T) {
		t.Chdir(t.TempDir())
		client := &http.Client{Transport: httpRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			resp := &http.Response{StatusCode: 200, Header: make(http.Header), Request: req, Body: io.NopCloser(bytes.NewReader(zipData))}
			switch req.URL.String() {
			case mirrorURL:
				resp.StatusCode = http.StatusFound
				resp.Header.Set("Location", customGitHubURL)
			case customGitHubURL:
				resp.StatusCode = http.StatusFound
				resp.Header.Set("Location", legacyStatPanURL)
			case legacyStatPanURL:
				t.Fatalf("blocked StatPan legacy hop must never be requested: %s", req.URL)
			default:
				t.Fatalf("unexpected URL: %s", req.URL)
			}
			return resp, nil
		})}
		code, stdout, stderr := runTest([]string{"catalog", "install", "datapan-registry", "--url", mirrorURL, "--json"}, nil, client)
		if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
			t.Fatalf("mirror -> custom -> StatPan legacy chain must be blocked: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
	})

	t.Run("mirror -> CDN directly without non-StatPan GitHub hop is still blocked", func(t *testing.T) {
		t.Chdir(t.TempDir())
		client := &http.Client{Transport: httpRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			resp := &http.Response{StatusCode: 200, Header: make(http.Header), Request: req, Body: io.NopCloser(bytes.NewReader(zipData))}
			switch req.URL.String() {
			case mirrorURL:
				resp.StatusCode = http.StatusFound
				resp.Header.Set("Location", cdnURL)
			case cdnURL:
				t.Fatalf("blocked direct CDN legacy hop must never be requested: %s", req.URL)
			default:
				t.Fatalf("unexpected URL: %s", req.URL)
			}
			return resp, nil
		})}
		code, stdout, stderr := runTest([]string{"catalog", "install", "datapan-registry", "--url", mirrorURL, "--json"}, nil, client)
		if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
			t.Fatalf("mirror -> CDN direct legacy chain must be blocked: code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
	})
}

func TestOptInLegacyCDNQueryParamPreservedAndSecretsStripped(t *testing.T) {
	t.Chdir(t.TempDir())
	const cdnURL = "https://release-assets.githubusercontent.com/github-production-release-asset-2e65be/123/456?name=datapan-registry-snapshot.zip&sig=TOPSECRET&token=SHOULDSTRIP"
	registry := `[{"id":"318","title":"CDN 쿼리 레거시 마커 보존","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != cdnURL {
			t.Fatalf("unexpected URL: %s", req.URL)
		}
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(bytes.NewReader(zipData)),
			Header:     make(http.Header),
			Request:    req,
		}, nil
	})
	code, stdout, stderr := runTest([]string{"catalog", "install", "datapan-registry", "--url", cdnURL, "--json"}, nil, client)
	if code != exitRequest || stderr != "" || !strings.Contains(stdout, `"category": "legacy_github_release_blocked"`) {
		t.Fatalf("expected default install to block legacy CDN query param: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "TOPSECRET") || strings.Contains(stdout, "SHOULDSTRIP") {
		t.Fatalf("error output leaked presigned secrets: %s", stdout)
	}
	code, stdout, stderr = runTest([]string{"catalog", "install", "datapan-registry", "--url", cdnURL, "--allow-legacy-github-release", "--json"}, nil, client)
	if code != exitOK || stderr != "" || !strings.Contains(stdout, `"legacy_source_warning"`) {
		t.Fatalf("expected opt-in install to succeed with legacy warning: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "TOPSECRET") || strings.Contains(stdout, "SHOULDSTRIP") {
		t.Fatalf("opt-in output leaked presigned secrets: %s", stdout)
	}
	prov, err := readRegistryInstallProvenance(defaultRegistryInstallProvenancePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prov.AssetURL, "TOPSECRET") || strings.Contains(prov.AssetURL, "SHOULDSTRIP") {
		t.Fatalf("provenance leaked presigned secrets: %s", prov.AssetURL)
	}
	noNet := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("offline status/doctor must not hit network, got %s", req.URL)
		return nil, nil
	})
	for _, cmd := range []string{"status", "doctor"} {
		code, out, errOut := runTest([]string{cmd, "--json"}, nil, noNet)
		if code != exitOK || errOut != "" {
			t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
		}
		var payload struct {
			RegistryRelease registryReleaseStatus `json:"registry_release"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("decode %s JSON: %v", cmd, err)
		}
		rr := payload.RegistryRelease
		if !rr.LegacySource || rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || rr.Reason != "legacy_github_release_source" {
			t.Fatalf("%s lost legacy provenance classification after sanitization: %#v", cmd, rr)
		}
	}
}

func TestLegacyProvenanceDiagnosticsCoexistWithIntegrityMismatch(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"319","title":"무결성 불일치와 레거시 진단 공존","provider":"data.go.kr","priority":"P2","operations":[]}]`
	zipData := zipBytesForTest(t, datapanRegistryZipRegistryPath, registry)
	const asset = "https://github.com/StatPan/datapan-registry/releases/download/v2026.07.15/datapan-registry-snapshot.zip"
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != asset {
			t.Fatalf("unexpected URL: %s", req.URL)
		}
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(bytes.NewReader(zipData)),
			Header:     make(http.Header),
			Request:    req,
		}, nil
	})
	code, stdout, stderr := runTest([]string{"catalog", "install", "datapan-registry", "--url", asset, "--allow-legacy-github-release", "--json"}, nil, client)
	if code != exitOK || stderr != "" {
		t.Fatalf("opt-in install failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if err := os.WriteFile(defaultRegistryPath, []byte(strings.Replace(registry, "공존", "수정됨", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	noNet := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("offline status/doctor must not hit network, got %s", req.URL)
		return nil, nil
	})
	for _, cmd := range []string{"status", "doctor"} {
		code, out, errOut := runTest([]string{cmd, "--json"}, nil, noNet)
		if code != exitOK || errOut != "" {
			t.Fatalf("%s failed: code=%d out=%s err=%s", cmd, code, out, errOut)
		}
		var payload struct {
			RegistryRelease registryReleaseStatus `json:"registry_release"`
			RegistryTrust   registryTrustContext  `json:"registry_trust"`
			NextSteps       []string              `json:"next_steps"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("decode %s JSON: %v", cmd, err)
		}
		rr := payload.RegistryRelease
		if rr.RegistryDigestMatches == nil || *rr.RegistryDigestMatches || rr.Reason != "registry_digest_mismatch" {
			t.Fatalf("%s lost integrity mismatch diagnostics: %#v", cmd, rr)
		}
		if !rr.LegacySource || rr.Stale == nil || !*rr.Stale || rr.Current == nil || *rr.Current || rr.Warning == "" {
			t.Fatalf("%s suppressed legacy provenance diagnostics on integrity mismatch: %#v", cmd, rr)
		}
		if !slices.Contains(rr.NextSteps, "datapan catalog install datapan-registry --json") {
			t.Fatalf("%s missing Hugging Face refresh next step in registry_release: %v", cmd, rr.NextSteps)
		}
		if !slices.Contains(payload.RegistryTrust.ReasonCodes, "registry_digest_mismatch") ||
			!slices.Contains(payload.RegistryTrust.ReasonCodes, "legacy_github_release_source") {
			t.Fatalf("%s registry_trust missing coexisting reason codes: %v", cmd, payload.RegistryTrust.ReasonCodes)
		}
	}
}
