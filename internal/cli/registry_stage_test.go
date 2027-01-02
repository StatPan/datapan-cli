package cli

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func installRegistrySample(value string) error {
	return commitRegistryInstall(defaultRegistryPath, []byte(value), defaultReleaseDir, map[string][]byte{"data": []byte(value)}, defaultRegistryInstallProvenancePath, []byte(value))
}

// A child may see /private/var where its parent used /var on macOS.
func inRegistryChildDir(expected string) bool {
	cwd, err := os.Stat(".")
	if err != nil {
		return false
	}
	want, err := os.Stat(expected)
	return err == nil && os.SameFile(cwd, want)
}

func TestRegistryChildDirIdentity(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	t.Chdir(dir)
	if !inRegistryChildDir(dir) || inRegistryChildDir(other) || inRegistryChildDir(filepath.Join(other, "missing")) {
		t.Fatal("expected only the current directory to match")
	}
	if runtime.GOOS != "windows" {
		alias := filepath.Join(other, "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Fatal(err)
		}
		if !inRegistryChildDir(alias) {
			t.Fatal("rejected an alias of the current directory")
		}
	}
}

func TestStageCrash(t *testing.T) {
	if phase := os.Getenv("TEST_STAGE_CRASH_CHILD"); phase == "pre" || phase == "mid" {
		if !inRegistryChildDir(os.Getenv("TEST_STAGE_CRASH_DIR")) {
			t.Fatal("unexpected child working directory")
		}
		pause := func() { fmt.Println("READY"); time.Sleep(30 * time.Second); os.Exit(11) }
		if phase == "mid" {
			registryInstallRename = func(a, b string) error {
				if sameFilePath(b, defaultRegistryPath) && strings.Contains(a, ".stage-") {
					pause()
				}
				return os.Rename(a, b)
			}
			t.Fatal(installRegistrySample("bad"))
		}
		lock, err := lockRegistryInstall()
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		o, err := startStageOwner()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{defaultRegistryPath, defaultRegistryInstallProvenancePath, defaultRegistryInstallTransactionPath} {
			if _, err := o.file(name, []byte("partial"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := o.directory(defaultReleaseDir, map[string][]byte{"partial": []byte("bad")}); err != nil {
			t.Fatal(err)
		}
		pause()
		return
	}
	for _, phase := range []string{"pre", "mid"} {
		t.Run(phase, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := installRegistrySample("old"); err != nil {
				t.Fatal(err)
			}
			check := func(want string) {
				t.Helper()
				for _, name := range []string{defaultRegistryPath, defaultRegistryInstallProvenancePath, filepath.Join(defaultReleaseDir, "data")} {
					if b, e := os.ReadFile(name); e != nil || string(b) != want {
						t.Fatalf("%s: %s %v", name, b, e)
					}
				}
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestStageCrash$")
			dir, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Env = append(os.Environ(), "TEST_STAGE_CRASH_CHILD="+phase, "TEST_STAGE_CRASH_DIR="+dir)
			pipe, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			line, err := bufio.NewReader(pipe).ReadString('\n')
			if err != nil || strings.TrimSpace(line) != "READY" {
				t.Fatalf("child: %q %v", line, err)
			}
			count := func() int {
				paths, err := filepath.Glob(".datapan/.*.stage-v1-*")
				if err != nil {
					t.Fatal(err)
				}
				return len(paths)
			}
			n := count()
			if (phase == "pre" && n != 4) || (phase == "mid" && n != 2) {
				t.Fatalf("stages=%d", n)
			}
			if err := installRegistrySample("concurrent"); err == nil || !strings.Contains(err.Error(), "cannot lock Registry installation") || count() != n {
				t.Fatal("concurrent commit not blocked")
			}
			if phase == "mid" {
				if _, err := recoverRegistryInstallTransaction(defaultRegistryInstallTransactionPath); err == nil {
					t.Fatal("concurrent recovery")
				}
			}
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			if cmd.Wait() == nil {
				t.Fatal("child exited normally")
			}
			recovered, err := recoverRegistryInstallTransaction(defaultRegistryInstallTransactionPath)
			if err != nil || recovered != (phase == "mid") {
				t.Fatalf("recovery %v %v", recovered, err)
			}
			check("old")
			for i := 0; i < 2; i++ {
				if err := installRegistrySample("new"); err != nil {
					t.Fatal(err)
				}
				check("new")
				if count() != 0 {
					t.Fatal("orphan remains")
				}
			}
			t.Logf("%d active stages protected; recovered=%v; after retry=%d", n, recovered, count())
		})
	}
}

func TestStageGCGuard(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := installRegistrySample("old"); err != nil {
		t.Fatal(err)
	}
	o, err := startStageOwner()
	if err != nil {
		t.Fatal(err)
	}
	legacy := ".datapan/.release.stage-123456"
	unknown := stageOwner(strings.Repeat("A", 26)).path(defaultRegistryPath)
	owned := o.path(defaultRegistryPath)
	for _, path := range []string{legacy, unknown, owned, defaultRegistryInstallTransactionPath} {
		if err := os.WriteFile(path, []byte("hold"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if installRegistrySample("bad") == nil || !pathExists(owned) {
		t.Fatal("did not preserve on journal error")
	}
	if err := os.Remove(defaultRegistryInstallTransactionPath); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("release", o.path(defaultReleaseDir)); err != nil {
			t.Fatal(err)
		}
	}
	if err := installRegistrySample("new"); err != nil {
		t.Fatal(err)
	}
	if pathExists(owned) || !pathExists(legacy) || !pathExists(unknown) {
		t.Fatal("wrong GC scope")
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Readlink(o.path(defaultReleaseDir)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRegistryInstallLockTarget(t *testing.T) {
	t.Chdir(t.TempDir())
	err := commitRegistryInstall(".datapan/registry-install.lock", []byte("bad"), defaultReleaseDir, nil, defaultRegistryInstallProvenancePath, nil)
	if err == nil || !strings.Contains(err.Error(), "conflicts with the installation lock") {
		t.Fatalf("lock target: %v", err)
	}
	if err := installRegistrySample("ok"); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyJournalLockConflict(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := installRegistrySample("old"); err != nil {
		t.Fatal(err)
	}
	const path = ".datapan/registry-install.lock"
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	var targets []*registryInstallTarget
	for _, name := range []string{defaultReleaseDir, path, defaultRegistryInstallProvenancePath} {
		prefix := filepath.Join(filepath.Dir(name), "."+filepath.Base(name))
		targets = append(targets, &registryInstallTarget{Target: name, Staged: prefix + ".stage-old", Backup: prefix + ".backup-old", HadTarget: true})
	}
	for _, target := range targets[1:] {
		if err := os.WriteFile(target.Backup, []byte("backup"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeRegistryInstallTransaction(defaultRegistryInstallTransactionPath, targets); err != nil {
		t.Fatal(err)
	}
	for _, attempt := range []func() error{
		func() error {
			_, err := recoverRegistryInstallTransaction(defaultRegistryInstallTransactionPath)
			return err
		},
		func() error { return installRegistrySample("new") },
	} {
		if err := attempt(); err == nil || !strings.Contains(err.Error(), "conflicts with the installation lock") {
			t.Fatalf("recovery: %v", err)
		}
		after, err := os.Stat(path)
		if err != nil || !os.SameFile(before, after) || !pathExists(defaultRegistryInstallTransactionPath) || !pathExists(targets[1].Backup) || !pathExists(targets[2].Backup) {
			t.Fatal("recovery changed lock, journal or backups")
		}
	}
}

func TestCustomRegistryStageCollision(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := installRegistrySample("old"); err != nil {
		t.Fatal(err)
	}
	o, err := startStageOwner()
	if err != nil {
		t.Fatal(err)
	}
	abandoned := o.path(defaultRegistryPath)
	if err := os.WriteFile(abandoned, []byte("abandoned"), 0600); err != nil {
		t.Fatal(err)
	}
	release := o.path(defaultReleaseDir)
	if err := os.Mkdir(release, 0700); err != nil {
		t.Fatal(err)
	}
	custom := func(path string) error {
		return commitRegistryInstall(path, []byte("custom"), defaultReleaseDir, nil, defaultRegistryInstallProvenancePath, []byte("custom"))
	}
	paths := []string{abandoned, o.path(defaultRegistryInstallProvenancePath), o.path(defaultRegistryInstallTransactionPath), filepath.Join(release, "nested", "custom"), o.marker(), filepath.Join(o.marker(), "custom")}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(release, "alias"); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, filepath.Join("alias", "nested", "custom"))
	}
	for _, p := range paths {
		if err := custom(p); err == nil || !strings.Contains(err.Error(), "reserved Registry staging path") {
			t.Fatalf("custom install %s: %v", p, err)
		}
	}
	if b, err := os.ReadFile(abandoned); err != nil || string(b) != "abandoned" {
		t.Fatalf("stage overwritten: %q %v", b, err)
	}
	// A similar but non-reserved path is valid and must survive the next GC.
	safe := abandoned + ".custom"
	if err := custom(safe); err != nil {
		t.Fatal(err)
	}
	if err := installRegistrySample("next"); err != nil {
		t.Fatal(err)
	}
	if pathExists(abandoned) || pathExists(o.marker()) {
		t.Fatal("abandoned stage not collected")
	}
	if b, err := os.ReadFile(safe); err != nil || string(b) != "custom" {
		t.Fatalf("custom output lost: %q %v", b, err)
	}
}

func TestRegistryResolvedStage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix parent traversal semantics")
	}
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(".datapan/subdir", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".datapan/subdir", "alias"); err != nil {
		t.Fatal(err)
	}
	o, err := startStageOwner()
	if err != nil {
		t.Fatal(err)
	}
	target := "alias/../" + filepath.Base(o.path(defaultRegistryPath))
	err = commitRegistryInstall(target, []byte("custom"), defaultReleaseDir, nil, defaultRegistryInstallProvenancePath, nil)
	if err == nil || !strings.Contains(err.Error(), "reserved Registry staging path") || pathExists(o.path(defaultRegistryPath)) {
		t.Fatalf("resolved stage write: %v", err)
	}
}

func runRegistryMutation(args ...string) (int, string) {
	client := roundTripFunc(func(*http.Request) (*http.Response, error) {
		body := `{"currentCount":1,"data":[{"list_id":"999","list_title":"Fixture API","org_nm":"Fixture","end_point_url":"https://example.test/api","operation_nm":"List"}],"page":1,"perPage":1,"totalCount":1}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	code, out, stderr := runTest(append(args, "--json"), fakeEnv{"DATA_PORTAL_API_KEY": "fixture"}, client)
	return code, out + stderr
}

func TestRegistryImportStage(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := installRegistrySample("old"); err != nil {
		t.Fatal(err)
	}
	o, err := startStageOwner()
	if err != nil {
		t.Fatal(err)
	}
	target := o.path(defaultRegistryPath)
	run := func(path string) (int, string) {
		return runRegistryMutation("catalog", "import", "data-go-kr", "--output", path, "--pages", "1", "--per-page", "1")
	}
	if code, out := run(target); code != exitRequest || !strings.Contains(out, "reserved Registry staging path") || pathExists(target) {
		t.Fatalf("import %d %s", code, out)
	}
	safe := target + ".custom"
	if code, out := run(safe); code != exitOK {
		t.Fatal(out)
	}
	if err := installRegistrySample("next"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(safe); err != nil || !strings.Contains(string(data), `"id": "999"`) {
		t.Fatalf("import lost: %v %s", err, data)
	}
}

func TestRegistryUpdateLock(t *testing.T) {
	t.Chdir(t.TempDir())
	const target = ".datapan/registry-install.lock"
	if err := os.Mkdir(".datapan", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(`[{"id":"100","title":"Old","provider":"data.go.kr","operations":[]}]`), 0600); err != nil {
		t.Fatal(err)
	}
	held, err := lockRegistryInstall()
	if err != nil {
		t.Fatal(err)
	}
	before, err := held.Stat()
	if err != nil {
		t.Fatal(err)
	}
	run := func() (int, string) {
		return runRegistryMutation("catalog", "update", "data-go-kr", "--registry", target, "--apply", "--backup")
	}
	code, out := run()
	after, err := os.Stat(target)
	if err != nil || !os.SameFile(before, after) || code == exitOK {
		held.Close()
		t.Fatalf("update changed held lock: %d %v %s", code, err, out)
	}
	if second, err := lockRegistryInstall(); err == nil {
		second.Close()
		held.Close()
		t.Fatal("second lock acquired")
	}
	held.Close()
	if code, out := run(); code != exitRequest || !strings.Contains(out, "conflicts with the installation lock") {
		t.Fatalf("unheld lock target: %d %s", code, out)
	}
	if backups, err := filepath.Glob(target + ".bak.*"); err != nil || len(backups) != 0 {
		t.Fatalf("unexpected backups: %v %v", backups, err)
	}
}

func TestRegistryEnrichLock(t *testing.T) {
	t.Chdir(t.TempDir())
	registry := `[{"id":"15005231","title":"Fixture","provider":"data.go.kr","operations":[],"source":{"system":"data.go.kr","raw":{"api_type":"LINK","list_id":"15005231","list_title":"Fixture"}}}]`
	if err := installRegistrySample(registry); err != nil {
		t.Fatal(err)
	}
	called := false
	client := roundTripFunc(func(*http.Request) (*http.Response, error) {
		called = true
		if err := installRegistrySample("new"); err == nil || !strings.Contains(err.Error(), "cannot lock Registry installation") {
			t.Errorf("install during enrichment: %v", err)
		}
		body := `<a href="https://data.gg.go.kr/portal/data/service/selectServicePage.do?page=1&amp;infId=ABC&amp;infSeq=3" onclick="fn_LinkApiRequest('uddi:test')">link</a>`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	code, out, stderr := runTest([]string{"catalog", "enrich", "link-details", "--json"}, nil, client)
	if !called || code != exitOK {
		t.Fatalf("enrich called=%v: %d %s %s", called, code, out, stderr)
	}
	if err := installRegistrySample(registry); err != nil {
		t.Fatal(err)
	}
	called = false
	code, out, stderr = runTest([]string{"catalog", "enrich", "link-details", "--output=", "--json"}, nil, client)
	if !called || code != exitOK {
		t.Fatalf("empty output: %d %s %s", code, out, stderr)
	}
	if err := installRegistrySample("after"); err != nil {
		t.Fatal(err)
	}
}

func TestRegistryInstallDestinationConflict(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := commitRegistryInstall(defaultRegistryInstallProvenancePath, []byte("custom"), defaultReleaseDir, nil, defaultRegistryInstallProvenancePath, []byte("new")); err == nil || pathExists(defaultReleaseDir) || pathExists(defaultRegistryInstallProvenancePath) {
		t.Fatalf("fresh conflicting installation: %v", err)
	}
	if err := installRegistrySample("old"); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{defaultRegistryInstallProvenancePath, defaultReleaseDir, filepath.Join(defaultReleaseDir, "data")} {
		if err := commitRegistryInstall(target, []byte("custom"), defaultReleaseDir, nil, defaultRegistryInstallProvenancePath, []byte("new")); err == nil {
			t.Errorf("accepted conflicting destination %s", target)
		}
		for _, path := range []string{defaultRegistryPath, defaultRegistryInstallProvenancePath, filepath.Join(defaultReleaseDir, "data")} {
			if data, err := os.ReadFile(path); err != nil || string(data) != "old" {
				t.Fatalf("changed %s: %q %v", path, data, err)
			}
		}
	}
}

func TestRegistryUnstableParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlinks")
	}
	for _, kind := range []string{"stage", "release", "chained"} {
		t.Run(kind, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := installRegistrySample("old"); err != nil {
				t.Fatal(err)
			}
			parent := defaultReleaseDir
			if kind == "stage" {
				owner, err := startStageOwner()
				if err != nil {
					t.Fatal(err)
				}
				parent = owner.path(defaultReleaseDir)
				if err := os.Mkdir(parent, 0700); err != nil {
					t.Fatal(err)
				}
			}
			external := t.TempDir()
			alias := filepath.Join(parent, "alias")
			if err := os.Symlink(external, alias); err != nil {
				t.Fatal(err)
			}
			if kind == "chained" {
				if err := os.Symlink(alias, "shortcut"); err != nil {
					t.Fatal(err)
				}
				alias = "shortcut"
			}
			output := filepath.Join(alias, "registry.json")
			code, out := runRegistryMutation("catalog", "import", "data-go-kr", "--output", output, "--pages", "1", "--per-page", "1")
			if code != exitRequest || pathExists(output) {
				t.Errorf("unstable import: %d %.80s", code, out)
			}
			renamed := false
			original := registryInstallRename
			defer func() { registryInstallRename = original }()
			registryInstallRename = func(from, to string) error { renamed = true; return os.ErrPermission }
			err := commitRegistryInstall(output, []byte("new"), defaultReleaseDir, nil, defaultRegistryInstallProvenancePath, nil)
			registryInstallRename = original
			if err == nil || renamed || pathExists(defaultRegistryInstallTransactionPath) {
				t.Fatalf("expected rejection before journal or backup: %v renamed=%t", err, renamed)
			}
			if recovered, err := recoverRegistryInstallTransaction(defaultRegistryInstallTransactionPath); err != nil || recovered {
				t.Fatalf("unexpected recovery: %t %v", recovered, err)
			}
			if err := installRegistrySample("retry"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRegistryDefaultFileAncestor(t *testing.T) {
	t.Chdir(t.TempDir())
	target := filepath.Join(defaultRegistryPath, "nested.json")
	code, _ := runRegistryMutation("catalog", "import", "data-go-kr", "--output", target, "--pages", "1", "--per-page", "1")
	if code == exitOK || pathExists(defaultRegistryPath) {
		t.Fatalf("nested output accepted: %d", code)
	}
	if err := installRegistrySample("next"); err != nil {
		t.Fatal(err)
	}
}

func TestRegistrySharedWriter(t *testing.T) {
	if dir := os.Getenv("TEST_SHARED_WRITER_DIR"); dir != "" {
		if !inRegistryChildDir(dir) {
			t.Fatal("unexpected working directory")
		}
		target := filepath.Join(dir, "..", "shared.json")
		registryInstallRename = func(from, to string) error {
			if sameFilePath(to, target) {
				os.Exit(86)
			}
			return os.Rename(from, to)
		}
		t.Fatal(commitRegistryInstall(target, []byte("partial"), defaultReleaseDir, nil, defaultRegistryInstallProvenancePath, nil))
	}
	root := t.TempDir()
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	for _, dir := range []string{first, second} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(root, "shared.json")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	write := func() int {
		code, _ := runRegistryMutation("catalog", "import", "data-go-kr", "--output", target, "--pages", "1", "--per-page", "1")
		return code
	}
	t.Chdir(first)
	held, err := beginRegistryWrite(target)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(second)
	code := write()
	held.Close()
	if code == exitOK {
		t.Error("second writer entered during live write")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRegistrySharedWriter$")
	cmd.Dir = first
	cmd.Env = append(os.Environ(), "TEST_SHARED_WRITER_DIR="+first)
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatal("child did not interrupt")
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 86 {
		t.Fatalf("child: %v %s", err, out)
	}
	if write() == exitOK {
		t.Error("second writer entered before rollback")
	}
	project, err := lockRegistryInstall()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("source.json", []byte("backup"), 0600); err != nil {
		t.Fatal(err)
	}
	err = backupRegistryExclusive(project, "source.json", target)
	project.Close()
	if err == nil || pathExists(target) {
		t.Fatal("backup wrote into pending destination")
	}
	t.Chdir(first)
	if recovered, err := recoverRegistryInstallTransaction(defaultRegistryInstallTransactionPath); err != nil || !recovered {
		t.Fatalf("recovery: %v %v", recovered, err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "old" {
		t.Fatalf("rollback: %s %v", b, err)
	}
	t.Chdir(second)
	if write() != exitOK {
		t.Fatal("write blocked after recovery")
	}
}

func TestRegistryOverlappingOutputs(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	parent := filepath.Join(t.TempDir(), "custom.json")
	nested := filepath.Join(parent, "subdir", "nested.json")
	t.Chdir(first)
	held, err := beginRegistryWrite(parent)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(second)
	write := func() int {
		code, _ := runRegistryMutation("catalog", "import", "data-go-kr", "--output", nested, "--pages", "1", "--per-page", "1")
		return code
	}
	code := write()
	held.Close()
	if code == exitOK || pathExists(parent) {
		t.Fatalf("child created below live output: %d", code)
	}
	if write() != exitOK {
		t.Fatal("nested import failed after unlock")
	}
	t.Chdir(first)
	if err := commitRegistryInstall(parent, []byte("new"), defaultReleaseDir, nil, defaultRegistryInstallProvenancePath, nil); err == nil {
		t.Fatal("replaced parent directory")
	}
	if data, err := os.ReadFile(nested); err != nil || !strings.Contains(string(data), "999") {
		t.Fatalf("lost nested import: %v", err)
	}
}

func TestRegistryReservationBoundary(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	target := filepath.Join(t.TempDir(), "shared.json")
	t.Chdir(first)
	held, err := beginRegistryWrite(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := held.output.reserve(""); err != nil {
		t.Fatal(err)
	}
	// Simulate process death before journal publication or after its removal.
	held.output.file.Close()
	held.project.Close()
	t.Chdir(second)
	if other, err := beginRegistryWrite(target); err == nil {
		other.Close()
		t.Fatal("entered before cleanup")
	}
	t.Chdir(first)
	if err := installRegistrySample("next"); err != nil {
		t.Fatal(err)
	}
	t.Chdir(second)
	if err := commitRegistryInstall(target, []byte("new"), defaultReleaseDir, nil, defaultRegistryInstallProvenancePath, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != filepath.Base(target) && !strings.HasSuffix(e.Name(), ".lock") {
			t.Fatalf("orphan %s", e.Name())
		}
	}
}

func TestRegistryDefaultDraft(t *testing.T) {
	sources, err := datapanSchemaSources()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "schemas"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, src := range sources {
		if err := copyFile(src, filepath.Join(root, "schemas", schemaFileName(src))); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	if err := os.WriteFile("input.json", []byte(`[{"id":"100","title":"Old","provider":"data.go.kr","operations":[]}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		literal := "draft\\"
		codeLiteral, _, _ := runTest([]string{"catalog", "release", "draft", "--registry", "input.json", "--output-dir", literal, "--json"}, nil, nil)
		if codeLiteral != exitOK || !pathExists(filepath.Join(literal, "manifest.json")) || pathExists("draft") {
			t.Fatal("literal draft directory changed")
		}
		outside := t.TempDir()
		if err := os.Mkdir(filepath.Join(outside, "sub"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "sub"), "alias"); err != nil {
			t.Fatal(err)
		}
		code, _, _ := runTest([]string{"catalog", "release", "draft", "--registry", "input.json", "--output-dir", "alias/../.datapan/release", "--json"}, nil, nil)
		if code == exitOK || pathExists(defaultReleaseDir) {
			t.Fatal("ambiguous draft redirected to default release")
		}
	}
	draft := func() int {
		code, _, _ := runTest([]string{"catalog", "release", "draft", "--registry", "input.json", "--json"}, nil, nil)
		return code
	}
	lock, err := lockRegistryInstall()
	if err != nil {
		t.Fatal(err)
	}
	code := draft()
	lock.Close()
	if code == exitOK || pathExists(defaultReleaseDir) {
		t.Fatal("draft bypassed lock")
	}
	if code := draft(); code != exitOK || !pathExists(defaultReleaseManifestPath) {
		t.Fatalf("default draft: %d", code)
	}
}

func TestRegistryBackupNamespace(t *testing.T) {
	t.Chdir(t.TempDir())
	backup, err := registryInstallBackupPath("shared.json")
	if err != nil || pathExists(backup) {
		t.Fatalf("backup placeholder: %v", err)
	}
	if err := os.WriteFile(backup, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{backup, filepath.Join(".release.backup-1234", "nested.json"), ".custom.stage-12345"} {
		if code, _ := runRegistryMutation("catalog", "import", "data-go-kr", "--output", target, "--pages", "1", "--per-page", "1"); code == exitOK {
			t.Fatalf("accepted %s", target)
		}
	}
	if data, err := os.ReadFile(backup); err != nil || string(data) != "old" {
		t.Fatal("backup overwritten")
	}
}

func TestRegistryDraftReservation(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	for _, name := range []string{"schemas", "reports", "provenance", "reports/data-go-kr", "manifest.json", "reports/catalog-audit.json"} {
		root := t.TempDir()
		target := filepath.Join(root, name)
		t.Chdir(first)
		held, err := beginRegistryWrite(target)
		if err != nil {
			t.Fatal(err)
		}
		if err := held.output.reserve(""); err != nil {
			t.Fatal(err)
		}
		held.output.file.Close()
		held.project.Close()
		t.Chdir(second)
		if err := os.WriteFile("input.json", []byte(`[{"id":"100","title":"Old","provider":"data.go.kr","operations":[]}]`), 0600); err != nil {
			t.Fatal(err)
		}
		code, out, _ := runTest([]string{"catalog", "release", "draft", "--registry", "input.json", "--output-dir", root, "--json"}, nil, nil)
		if code == exitOK || !strings.Contains(out, "awaiting recovery") || pathExists(target) {
			t.Fatalf("draft conflict %s: %d %s", name, code, out)
		}
		t.Chdir(first)
		if err := installRegistrySample("next"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRegistryEmptyReservation(t *testing.T) {
	t.Chdir(t.TempDir())
	held, err := beginRegistryWrite(filepath.Join(t.TempDir(), "shared.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := held.output.reserve(""); err != nil {
		t.Fatal(err)
	}
	pending := held.output.pending
	if err := os.Remove(filepath.Join(pending, held.output.owner)); err != nil {
		t.Fatal(err)
	}
	held.output.file.Close()
	held.project.Close()
	for range 2 {
		if err := installRegistrySample("next"); err != nil {
			t.Fatal(err)
		}
	}
	if pathExists(pending) || pathExists(reservationIntent) {
		t.Fatal("empty reservation survived")
	}
}

func TestRegistryPhysicalWorkingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("logical PWD is Unix-specific")
	}
	root := t.TempDir()
	project := filepath.Join(root, "project")
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(project, alias); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	t.Setenv("PWD", alias)
	held, err := beginRegistryWrite("../shared.json")
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "shared.json")
	t.Chdir(t.TempDir())
	if other, err := beginRegistryWrite(target); err == nil {
		other.Close()
		t.Error("acquired physical target twice")
	}
	t.Chdir(project)
	t.Setenv("PWD", alias)
	if err := held.output.reserve(""); err != nil {
		t.Fatal(err)
	}
	held.output.file.Close()
	held.project.Close()
	t.Setenv("PWD", project)
	if err := installRegistrySample("next"); err != nil {
		t.Fatal(err)
	}
	if pathExists(held.output.pending) || pathExists(reservationIntent) {
		t.Fatal("reservation survived PWD change")
	}
}

func TestRegistryLiteralSeparator(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("backslash is a path separator")
	}
	first := t.TempDir()
	t.Chdir(first)
	target := filepath.Join(t.TempDir(), "shared")
	held, err := beginRegistryWrite(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := held.output.reserve(""); err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	defer t.Chdir(first)
	t.Chdir(t.TempDir())
	out := target + "\\nested.json"
	code, _ := runRegistryMutation("catalog", "import", "data-go-kr", "--output", out, "--pages", "1", "--per-page", "1")
	if code != exitOK || !pathExists(out) || pathExists(target) {
		t.Fatalf("incorrect parent for literal backslash: %d", code)
	}
}

func TestLegacyJournalSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privileges")
	}
	t.Chdir(t.TempDir())
	if err := installRegistrySample("old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(defaultRegistryPath, "linked.json"); err != nil {
		t.Fatal(err)
	}
	var targets []*registryInstallTarget
	for _, name := range []string{defaultReleaseDir, "linked.json", defaultRegistryInstallProvenancePath} {
		prefix := filepath.Join(filepath.Dir(name), "."+filepath.Base(name))
		targets = append(targets, &registryInstallTarget{Target: name, Staged: prefix + ".stage-old", Backup: prefix + ".backup-old", HadTarget: true})
	}
	if err := writeRegistryInstallTransaction(defaultRegistryInstallTransactionPath, targets); err != nil {
		t.Fatal(err)
	}
	if ok, err := recoverRegistryInstallTransaction(defaultRegistryInstallTransactionPath); !ok || err != nil {
		t.Fatalf("legacy rollback: %v %v", ok, err)
	}
	if dst, err := os.Readlink("linked.json"); err != nil || dst != defaultRegistryPath {
		t.Fatal("changed prior symlink")
	}
	if lock, err := beginRegistryWrite("linked.json"); err == nil {
		lock.Close()
		t.Fatal("new write permitted a symlink")
	}
}

func TestRegistryDraftSnapshot(t *testing.T) {
	root := t.TempDir()
	first := t.TempDir()
	t.Chdir(first)
	shared := releaseDraftPaths(root).RegistryPath
	held, err := beginRegistryWrite(shared)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	defer t.Chdir(first)
	t.Chdir(t.TempDir())
	// A missing input would fail to load if the draft read it before locking.
	code, out, _ := runTest([]string{"catalog", "release", "draft", "--registry", shared, "--output-dir", root, "--json"}, nil, nil)
	if code == exitOK || !strings.Contains(out, "cannot lock Registry installation") {
		t.Fatalf("expected contention before source read: %d %s", code, out)
	}
}

func TestRegistryBackupCollision(t *testing.T) {
	t.Chdir(t.TempDir())
	lock, err := beginRegistryWrite("source.json")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	paths := map[string]string{}
	for _, value := range []string{"first", "second"} {
		if err := os.WriteFile("source.json", []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		name, err := backupRegistrySnapshot(lock.project, "source.json", "source.json.bak.20261228T110000Z")
		if err != nil {
			t.Fatal(err)
		}
		paths[name] = value
	}
	if len(paths) != 2 {
		t.Fatal("backup reused")
	}
	for name, want := range paths {
		if data, err := os.ReadFile(name); err != nil || string(data) != want {
			t.Fatalf("backup %s: %v", name, err)
		}
	}
}

func TestLegacyJournalDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := installRegistrySample("old"); err != nil {
		t.Fatal(err)
	}
	const target = "custom.json"
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(target, "original")
	if err := os.WriteFile(child, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	var targets []*registryInstallTarget
	for _, name := range []string{defaultReleaseDir, target, defaultRegistryInstallProvenancePath} {
		prefix := filepath.Join(filepath.Dir(name), "."+filepath.Base(name))
		targets = append(targets, &registryInstallTarget{Target: name, Staged: prefix + ".stage-1234", Backup: prefix + ".backup-1234", HadTarget: true})
	}
	if err := writeRegistryInstallTransaction(defaultRegistryInstallTransactionPath, targets); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(defaultReleaseDir, targets[0].Backup); err != nil {
		t.Fatal(err)
	}
	if ok, err := recoverRegistryInstallTransaction(defaultRegistryInstallTransactionPath); err != nil || !ok || pathExists(defaultRegistryInstallTransactionPath) {
		t.Fatalf("legacy recovery: %t %v", ok, err)
	}
	if lock, err := beginRegistryWrite(target); err == nil {
		lock.Close()
		t.Fatal("directory writable as file")
	}
	for _, name := range []string{child, filepath.Join(defaultReleaseDir, "data")} {
		if data, err := os.ReadFile(name); err != nil || string(data) != "old" {
			t.Fatalf("%s: %q %v", name, data, err)
		}
	}
}

func TestRegistryReadOnlyCWD(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix directory permissions")
	}
	cwd := t.TempDir()
	target := filepath.Join(t.TempDir(), "shared.json")
	t.Chdir(t.TempDir())
	held, err := beginRegistryWrite(target)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	if err := os.Chmod(cwd, 0555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(cwd, 0700)
	run := func() (int, string) {
		return runRegistryMutation("catalog", "import", "data-go-kr", "--output", target, "--pages", "1", "--per-page", "1")
	}
	code, msg := run()
	held.Close()
	if code == exitOK || !strings.Contains(msg, "cannot lock Registry installation") {
		t.Errorf("shared lock: %d %s", code, msg)
	}
	for range 2 {
		if code, msg := run(); code != exitOK {
			t.Fatalf("import: %d %s", code, msg)
		}
		if data, err := os.ReadFile(target); err != nil || !strings.Contains(string(data), "999") {
			t.Fatalf("missing import: %v", err)
		}
	}
}
