package cli

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/StatPan/datapan-cli/internal/datago"
)

// A sync replaces the previous table only after the new table is complete.
// These cases failed on 0.1.49: the previous rows files disappeared and the
// command still exited 0.
const wantTableNotUpdated = 7

const syncKeepRegistry = `[{"id":"999","title":"Synthetic","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://apis.data.go.kr/test/list"}]}]`

type syncKeepResponse struct {
	name, body, contentType string
	status, code            int
	reason                  string
}

var syncKeepResponses = []syncKeepResponse{
	{"xml", `<response><header><resultCode>00</resultCode></header><body><items><item><v>9</v></item></items><totalCount>1</totalCount></body></response>`, "application/xml", 200, wantTableNotUpdated, "xml_not_tabular"},
	// XML that cannot be read to its end cannot be checked for the key, so it
	// is refused before anything is stored (reason "" = request_failed).
	{"truncated-xml", `<response><header><resultCode>00</resultCode></header><body><items><item><v>9</v></item>`, "application/xml", 200, exitRequest, ""},
	{"csv", "v\n9\n", "text/csv", 200, wantTableNotUpdated, "not_tabular"},
	{"truncated-json", `{"response":{"header":{"resultCode":"00"},"body":{"items":{"item":[{"v":9},`, "application/json", 200, wantTableNotUpdated, "incomplete_json"},
	{"empty", "", "application/json", 200, wantTableNotUpdated, "empty_response"},
	{"json-without-rows", `{"response":{"header":{"resultCode":"00"},"body":{"note":"no table here"}}}`, "application/json", 200, wantTableNotUpdated, "rows_not_found"},
	// Zero is not confirmed without a normal result code or with totals that disagree.
	{"zero-without-code", `{"response":{"body":{"totalCount":0}}}`, "application/json", 200, wantTableNotUpdated, "rows_not_found"},
	{"zero-totals-disagree", `{"response":{"header":{"resultCode":"00"},"body":{"totalCount":0,"meta":{"totalCount":3}}}}`, "application/json", 200, wantTableNotUpdated, "rows_not_found"},
	{"zero-with-object", `{"response":{"header":{"resultCode":"00"},"body":{"totalCount":0,"data":{"name":"x"}}}}`, "application/json", 200, wantTableNotUpdated, "rows_not_found"},
	{"provider-error", `{"response":{"header":{"resultCode":"30","resultMsg":"SERVICE ERROR"}}}`, "application/json", 200, exitRequest, "response_not_ok"},
	{"http-500", `{"error":"unavailable"}`, "application/json", 500, exitRequest, "response_not_ok"},
}

type syncKeepResult struct {
	OK            bool   `json:"ok"`
	Error         string `json:"error"`
	Reason        string `json:"reason"`
	PreviousTable string `json:"previous_table"`
	CacheDir      string `json:"cache_dir"`
	ReceivedDir   string `json:"received_dir"`
}

func syncKeepRun(t *testing.T, body, contentType string, status int, extra ...string) (int, string, string, int) {
	t.Helper()
	calls := 0
	client := roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		resp := pacedTestResponse(status, body, "")
		resp.Header.Set("Content-Type", contentType)
		return resp, nil
	})
	env := fakeEnv{"DATAPAN_REGISTRY_PATH": "registry.json", "DATA_PORTAL_API_KEY": "synthetic"}
	args := append([]string{"sync", "999", "--output-dir", "cache"}, extra...)
	code, out, stderr := runTest(args, env, client)
	return code, out, stderr, calls
}

func syncKeepGoodSync(t *testing.T, value string) {
	t.Helper()
	code, out, stderr, _ := syncKeepRun(t, `{"rows":[{"v":"`+value+`"},{"v":"`+value+`-2"},{"v":"`+value+`-3"}]}`, "application/json", 200, "--json")
	if code != exitOK {
		t.Fatalf("good sync %s: code=%d out=%s stderr=%s", value, code, out, stderr)
	}
	rows, err := os.ReadFile(filepath.Join("cache", "rows.json"))
	if err != nil || !strings.Contains(string(rows), value) {
		t.Fatalf("good sync %s did not write its table: %v %s", value, err, rows)
	}
	checkSyncSetConsistent(t, "cache")
}

// snapshotTree reads every file below dir as bytes.
func snapshotTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// checkSyncSetConsistent reads the manifest of one set and compares its
// inventory with the files on disk, byte count and SHA-256, in both directions.
func checkSyncSetConsistent(t *testing.T, dir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("%s: no manifest: %v", dir, err)
	}
	var manifest struct {
		Files []struct {
			Path   string `json:"path"`
			Bytes  int    `json:"bytes"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("%s: manifest invalid: %v", dir, err)
	}
	listed := map[string]bool{"manifest.json": true}
	for _, f := range manifest.Files {
		name := filepath.Base(filepath.FromSlash(f.Path))
		listed[name] = true
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: manifest lists missing %s: %v", dir, name, err)
		}
		if len(data) != f.Bytes || fmt.Sprintf("%x", sha256.Sum256(data)) != f.SHA256 {
			t.Fatalf("%s: %s does not match its manifest", dir, name)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !listed[e.Name()] {
			t.Fatalf("%s: %s is not in the manifest", dir, e.Name())
		}
	}
}

func syncKeepResultOf(t *testing.T, out string) syncKeepResult {
	t.Helper()
	var r syncKeepResult
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("sync output is not JSON: %v %s", err, out)
	}
	return r
}

func TestSyncKeepsPreviousTableWhenNewTableCannotBeBuilt(t *testing.T) {
	for _, start := range []string{"previous", "none"} {
		for _, resp := range syncKeepResponses {
			t.Run(start+"/"+resp.name, func(t *testing.T) {
				t.Chdir(t.TempDir())
				if err := os.WriteFile("registry.json", []byte(syncKeepRegistry), 0o600); err != nil {
					t.Fatal(err)
				}
				var before map[string]string
				if start == "previous" {
					syncKeepGoodSync(t, "old")
					before = snapshotTree(t, "cache")
				}
				code, out, stderr, calls := syncKeepRun(t, resp.body, resp.contentType, resp.status, "--json")
				if calls != 1 || code != resp.code {
					t.Fatalf("code=%d want %d calls=%d out=%s stderr=%s", code, resp.code, calls, out, stderr)
				}
				r := syncKeepResultOf(t, out)
				wantPrevious := map[string]string{"previous": "kept", "none": "none"}[start]
				wantError := "sync_table_not_updated"
				if resp.reason == "" {
					wantError = "request_failed"
				}
				if r.OK || r.Error != wantError || r.Reason != resp.reason || r.PreviousTable != wantPrevious {
					t.Fatalf("result=%+v out=%s", r, out)
				}
				// The previous set is unchanged byte for byte, or no set appears.
				if start == "previous" {
					if after := snapshotTree(t, "cache"); !maps.Equal(after, before) {
						t.Fatalf("previous table changed: before=%v after=%v", keys(before), keys(after))
					}
					checkSyncSetConsistent(t, "cache")
				} else if _, err := os.Lstat("cache"); !os.IsNotExist(err) {
					t.Fatalf("a failed first sync created a table folder: %v", err)
				}
				if resp.reason == "" {
					if _, err := os.Lstat("cache.received"); r.ReceivedDir != "" || !os.IsNotExist(err) {
						t.Fatalf("a refused response must not be stored: %q %v", r.ReceivedDir, err)
					}
					syncKeepGoodSync(t, "new")
					return
				}
				// The received response is kept apart from the table folder.
				rel, err := filepath.Rel("cache", r.ReceivedDir)
				if r.ReceivedDir == "" || err != nil || rel == "." || !strings.HasPrefix(rel, "..") {
					t.Fatalf("received response must be outside the table folder: %q", r.ReceivedDir)
				}
				checkSyncSetConsistent(t, r.ReceivedDir)
				checkManifestPathsIn(t, r.ReceivedDir)
				raw, err := os.ReadFile(filepath.Join(r.ReceivedDir, "response.json"))
				var envelope struct {
					Body string `json:"body"`
				}
				if err != nil || json.Unmarshal(raw, &envelope) != nil || envelope.Body != resp.body {
					t.Fatalf("received response not kept as sent: %v %s", err, raw)
				}
				for _, name := range []string{"rows.json", "rows.csv"} {
					if _, err := os.Stat(filepath.Join(r.ReceivedDir, name)); !os.IsNotExist(err) {
						t.Fatalf("received folder must not hold a table: %s", name)
					}
				}
				receivedBefore := snapshotTree(t, r.ReceivedDir)

				// A later good sync replaces the table and leaves the received copy alone.
				syncKeepGoodSync(t, "new")
				if maps.Equal(snapshotTree(t, "cache"), before) {
					t.Fatal("retry did not replace the table")
				}
				if !maps.Equal(snapshotTree(t, r.ReceivedDir), receivedBefore) {
					t.Fatal("retry changed the received copy")
				}
			})
		}
	}
}

// A normal zero-result response is a complete, empty table: it replaces the
// previous table and the command succeeds.
func TestSyncConfirmedZeroIsNotAFailure(t *testing.T) {
	zero := map[string]string{
		"items-empty-string": `{"response":{"header":{"resultCode":"00","resultMsg":"NORMAL SERVICE."},"body":{"items":"","numOfRows":10,"pageNo":1,"totalCount":0}}}`,
		"items-empty-array":  `{"response":{"header":{"resultCode":"00","resultMsg":"NORMAL SERVICE."},"body":{"items":[],"numOfRows":10,"pageNo":1,"totalCount":0}}}`,
		"item-null":          `{"response":{"header":{"resultCode":"00"},"body":{"items":{"item":null},"totalCount":0}}}`,
		"no-items":           `{"response":{"header":{"resultCode":"00"},"body":{"numOfRows":10,"pageNo":1,"totalCount":0}}}`,
		"numeric-code":       `{"response":{"header":{"resultCode":0},"body":{"totalCount":"0"}}}`,
	}
	for _, start := range []string{"previous", "none"} {
		for name, body := range zero {
			t.Run(start+"/"+name, func(t *testing.T) {
				t.Chdir(t.TempDir())
				if err := os.WriteFile("registry.json", []byte(syncKeepRegistry), 0o600); err != nil {
					t.Fatal(err)
				}
				if start == "previous" {
					syncKeepGoodSync(t, "old")
				}
				code, out, stderr, _ := syncKeepRun(t, body, "application/json", 200, "--json")
				if code != exitOK {
					t.Fatalf("normal zero failed: code=%d out=%s stderr=%s", code, out, stderr)
				}
				rows, err := os.ReadFile(filepath.Join("cache", "rows.json"))
				var table struct {
					Rows []map[string]any `json:"rows"`
				}
				if err != nil || json.Unmarshal(rows, &table) != nil || table.Rows == nil || len(table.Rows) != 0 {
					t.Fatalf("zero table not written: %v %s", err, rows)
				}
				checkSyncSetConsistent(t, "cache")
				if _, err := os.Lstat("cache.received"); !os.IsNotExist(err) {
					t.Fatalf("a normal zero must not be stored as a received-only response: %v", err)
				}
			})
		}
	}
}

// Responses with a row slot still become a table and succeed as on 0.1.49,
// whatever their counts say: a filtered zero, an empty page past the end, or
// rows beside a zero total. Judging counts against the request is #290.
func TestSyncTableResponsesStillSucceed(t *testing.T) {
	cases := map[string]struct {
		body string
		rows int
	}{
		"filtered-zero":       {`{"currentCount":0,"data":[],"matchCount":0,"page":1,"perPage":10,"totalCount":20}`, 0},
		"past-end-page":       {`{"data":[],"totalCount":2}`, 0},
		"empty-items-total-2": {`{"response":{"header":{"resultCode":"00"},"body":{"items":[],"totalCount":2}}}`, 0},
		"rows-total-zero":     {`{"response":{"header":{"resultCode":"00"},"body":{"items":{"item":[{"v":9}]},"totalCount":0}}}`, 1},
		"bare-array":          {`[]`, 0},
		"rows-key":            {`{"rows":[]}`, 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("registry.json", []byte(syncKeepRegistry), 0o600); err != nil {
				t.Fatal(err)
			}
			syncKeepGoodSync(t, "old")
			code, out, stderr, _ := syncKeepRun(t, c.body, "application/json", 200, "--json")
			if code != exitOK {
				t.Fatalf("code=%d out=%s stderr=%s", code, out, stderr)
			}
			raw, err := os.ReadFile(filepath.Join("cache", "rows.json"))
			var table struct {
				Rows []map[string]any `json:"rows"`
			}
			if err != nil || json.Unmarshal(raw, &table) != nil || len(table.Rows) != c.rows {
				t.Fatalf("table not replaced as on 0.1.49: %v %s", err, raw)
			}
			checkSyncSetConsistent(t, "cache")
		})
	}
}

// A byte-order mark does not make JSON look like CSV in the reason.
func TestSyncTableReasonIgnoresByteOrderMark(t *testing.T) {
	for body, want := range map[string]string{
		"\ufeff{\"note\":1}":    "rows_not_found",
		"\ufeff{\"note\":":      "incomplete_json",
		"\ufeff<r><v>1</v></r>": "xml_not_tabular",
	} {
		if got, _ := syncTableReason(datago.ResponseEnvelope{OK: true, Body: body}); got != want {
			t.Errorf("%q: reason %s, want %s", body, got, want)
		}
	}
}

func TestSyncTableNotUpdatedHumanMessage(t *testing.T) {
	for _, start := range []string{"previous", "none"} {
		t.Run(start, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("registry.json", []byte(syncKeepRegistry), 0o600); err != nil {
				t.Fatal(err)
			}
			if start == "previous" {
				syncKeepGoodSync(t, "old")
			}
			xml := syncKeepResponses[0]
			code, out, stderr, _ := syncKeepRun(t, xml.body, xml.contentType, xml.status)
			if code != wantTableNotUpdated {
				t.Fatalf("code=%d out=%s stderr=%s", code, out, stderr)
			}
			want := map[string]string{"previous": "이전 표를 그대로 두었습니다", "none": "이전 정상본이 없습니다"}[start]
			for _, s := range []string{"새 표를 만들지 못했습니다", want, "cache.received"} {
				if !strings.Contains(stderr, s) {
					t.Fatalf("missing %q: stdout=%s stderr=%s", s, out, stderr)
				}
			}
			if strings.Contains(out, "integrity: ok") {
				t.Fatalf("failed sync must not look successful: %s", out)
			}
		})
	}
}

// A process that stops between the two renames of a commit leaves the old set
// in a hidden backup. The next sync restores it before doing anything else.
func TestSyncRecoversSetLeftByInterruptedCommit(t *testing.T) {
	setup := func(t *testing.T) map[string]string {
		t.Chdir(t.TempDir())
		if err := os.WriteFile("registry.json", []byte(syncKeepRegistry), 0o600); err != nil {
			t.Fatal(err)
		}
		syncKeepGoodSync(t, "old")
		return snapshotTree(t, "cache")
	}
	t.Run("target moved to backup", func(t *testing.T) {
		old := setup(t)
		if err := os.Rename("cache", ".cache.backup-v1-interrupted"); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(".cache.stage-interrupted", 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(".cache.stage-interrupted", "rows.json"), []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		xml := syncKeepResponses[0]
		code, out, stderr, _ := syncKeepRun(t, xml.body, xml.contentType, xml.status, "--json")
		if code != wantTableNotUpdated {
			t.Fatalf("code=%d out=%s stderr=%s", code, out, stderr)
		}
		if r := syncKeepResultOf(t, out); r.PreviousTable != "kept" {
			t.Fatalf("recovered set not reported as kept: %+v", r)
		}
		if !maps.Equal(snapshotTree(t, "cache"), old) {
			t.Fatal("interrupted commit: previous set was not restored byte for byte")
		}
		checkSyncSetConsistent(t, "cache")
		if _, err := os.Lstat(".cache.backup-v1-interrupted"); !os.IsNotExist(err) {
			t.Fatalf("restored backup still present: %v", err)
		}
		syncKeepGoodSync(t, "new")
	})
	t.Run("new set committed, old backup left", func(t *testing.T) {
		old := setup(t)
		writeTree(t, ".cache.backup-v1-leftover", old)
		syncKeepGoodSync(t, "new")
		current := snapshotTree(t, "cache")
		xml := syncKeepResponses[0]
		code, out, stderr, _ := syncKeepRun(t, xml.body, xml.contentType, xml.status, "--json")
		if code != wantTableNotUpdated {
			t.Fatalf("code=%d out=%s stderr=%s", code, out, stderr)
		}
		if !maps.Equal(snapshotTree(t, "cache"), current) {
			t.Fatal("current set changed")
		}
		checkSyncSetConsistent(t, "cache")
		if !maps.Equal(snapshotTree(t, ".cache.backup-v1-leftover"), old) {
			t.Fatal("an older backup must not be changed")
		}
	})
	t.Run("two backups and no set", func(t *testing.T) {
		first := setup(t)
		syncKeepGoodSync(t, "other")
		writeTree(t, ".cache.backup-v1-a", first)
		if err := os.Rename("cache", ".cache.backup-v1-b"); err != nil {
			t.Fatal(err)
		}
		a, b := snapshotTree(t, ".cache.backup-v1-a"), snapshotTree(t, ".cache.backup-v1-b")
		code, out, stderr, calls := syncKeepRun(t, `{"rows":[{"v":"x"}]}`, "application/json", 200, "--json")
		if code != exitRequest || calls != 0 {
			t.Fatalf("ambiguous recovery must stop before sending: code=%d calls=%d out=%s stderr=%s", code, calls, out, stderr)
		}
		if !strings.Contains(out, ".cache.backup-v1-a") || !strings.Contains(out, ".cache.backup-v1-b") {
			t.Fatalf("both backups must be named: %s", out)
		}
		if !maps.Equal(snapshotTree(t, ".cache.backup-v1-a"), a) || !maps.Equal(snapshotTree(t, ".cache.backup-v1-b"), b) {
			t.Fatal("backups changed")
		}
		if _, err := os.Lstat("cache"); !os.IsNotExist(err) {
			t.Fatalf("no set may be guessed: %v", err)
		}
	})
	t.Run("failure before the first rename", func(t *testing.T) {
		old := setup(t)
		original := registryInstallRename
		registryInstallRename = func(from, to string) error {
			if sameFilePath(from, "cache") {
				return errors.New("injected backup failure")
			}
			return os.Rename(from, to)
		}
		defer func() { registryInstallRename = original }()
		code, out, stderr, _ := syncKeepRun(t, `{"rows":[{"v":"x"}]}`, "application/json", 200, "--json")
		if code != exitRequest {
			t.Fatalf("code=%d out=%s stderr=%s", code, out, stderr)
		}
		if !maps.Equal(snapshotTree(t, "cache"), old) {
			t.Fatal("previous set changed")
		}
		checkSyncSetConsistent(t, "cache")
	})
}

// checkManifestPathsIn requires every inventory path to name a file in dir
// itself, so a received record never points into the table folder.
func checkManifestPathsIn(t *testing.T, dir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Files []struct {
			Path string `json:"path"`
		} `json:"files"`
		TableDir string `json:"table_dir"`
		Table    string `json:"table"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil || len(manifest.Files) == 0 {
		t.Fatalf("%s: manifest invalid: %v", dir, err)
	}
	for _, f := range manifest.Files {
		if !sameFilePath(filepath.Dir(filepath.FromSlash(f.Path)), dir) {
			t.Fatalf("%s: inventory path %s is outside the record", dir, f.Path)
		}
	}
	if manifest.Table != "not_built" || manifest.TableDir == "" || sameFilePath(manifest.TableDir, dir) {
		t.Fatalf("%s: record must name the untouched table folder: %+v", dir, manifest)
	}
}

// Shapes 0.1.49 could not read now become tables: an empty page sent as
// "items": "", Seoul Open Data <Service>.row, and JSON with a byte-order mark.
// A byte-order mark no longer hides a provider error.
func TestSyncReadsCommonResponseShapes(t *testing.T) {
	cases := []struct {
		name, body string
		code, rows int
	}{
		{"items-empty-string", `{"response":{"header":{"resultCode":"00","resultMsg":"NORMAL SERVICE."},"body":{"items":"","numOfRows":10,"pageNo":3,"totalCount":2}}}`, exitOK, 0},
		{"seoul-row", `{"TbPublicWifiInfo":{"list_total_count":2,"RESULT":{"CODE":"INFO-000","MESSAGE":"정상 처리되었습니다"},"row":[{"v":"s1"},{"v":"s2"}]}}`, exitOK, 2},
		{"bom-rows", "\ufeff" + `{"response":{"header":{"resultCode":"00"},"body":{"items":{"item":[{"v":"b1"}]},"totalCount":1}}}`, exitOK, 1},
		{"bom-provider-error", "\ufeff" + `{"response":{"header":{"resultCode":"30","resultMsg":"SERVICE ERROR"}}}`, exitRequest, -1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("registry.json", []byte(syncKeepRegistry), 0o600); err != nil {
				t.Fatal(err)
			}
			syncKeepGoodSync(t, "old")
			before := snapshotTree(t, "cache")
			code, out, stderr, _ := syncKeepRun(t, c.body, "application/json", 200, "--json")
			if code != c.code {
				t.Fatalf("code=%d want %d out=%s stderr=%s", code, c.code, out, stderr)
			}
			if c.rows < 0 {
				if !maps.Equal(snapshotTree(t, "cache"), before) {
					t.Fatal("provider error changed the table")
				}
				return
			}
			raw, err := os.ReadFile(filepath.Join("cache", "rows.json"))
			var table struct {
				Rows []map[string]any `json:"rows"`
			}
			if err != nil || json.Unmarshal(raw, &table) != nil || table.Rows == nil || len(table.Rows) != c.rows {
				t.Fatalf("table: %v %s", err, raw)
			}
			checkSyncSetConsistent(t, "cache")
		})
	}
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
