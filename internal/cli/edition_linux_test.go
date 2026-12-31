package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestFetchPreservesUnrecognizedDestination(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "saved")
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(out, "notes")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (deliveryFiles{}).refresh(out); err == nil {
		t.Fatal("accepted foreign result")
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "keep" {
		t.Fatalf("notes changed: %q %v", b, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatal("unexpected staging state", err)
	}
}

// The pending-review data must not be distributed with the CLI.
func TestFetchCandidateRoundTrip(t *testing.T) {
	root := os.Getenv("DATAPAN_TEST_REGIONAL_ROOT")
	if root == "" {
		t.Skip("set DATAPAN_TEST_REGIONAL_ROOT to the isolated publication root")
	}
	out := filepath.Join(t.TempDir(), "saved")
	run := func(ok bool, args ...string) []byte {
		t.Helper()
		var receipt, msg bytes.Buffer
		rc := selectEdition(args, &receipt, &msg)
		if (rc == 0) != ok || (!ok && receipt.Len() != 0) {
			t.Fatalf("%v: exit %d, %s", args, rc, msg.String())
		}
		return receipt.Bytes()
	}
	got := run(true, "--from", root, "--out", out)
	want, err := os.ReadFile(filepath.Join(root, "releases", "2024.0.1", "receipt.json"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("receipt mismatch", err)
	}
	old, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	run(false, "--from", root, "--out", out)
	run(false, "--release", regionalEdition, "--from", root, "--refresh", out)
	if !bytes.Equal(run(true, "--release", previewEdition, "--from", root, "--refresh", out), want) {
		t.Fatal("changed receipt")
	}
	backups, err := filepath.Glob(out + ".previous-*")
	if err != nil || len(backups) != 1 {
		t.Fatal(backups, err)
	}
	archived, err := os.Stat(backups[0])
	if err != nil || !os.SameFile(old, archived) {
		t.Fatal("original not retained", err)
	}
	for _, dir := range []string{out, backups[0]} {
		if !bytes.Equal(run(true, "--from", dir, "--verify-only"), want) {
			t.Fatal(dir)
		}
	}
	run(true, "--release", regionalEdition, "--from", root, "--out", out+"-historical")
}
