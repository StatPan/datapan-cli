package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Offline pilot. Pin the reviewed release, never resolve a moving latest pointer.
const regionalEdition = "korea.regional_baseline.v0@2024.0"

func saveHistorical(root, out string, w io.Writer) error {
	tmp, err := os.MkdirTemp(filepath.Dir(out), ".prior-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err = os.Mkdir(filepath.Join(tmp, "data"), 0700); err != nil {
		return err
	}
	var receipt bytes.Buffer
	if err = receiveRegional(root, filepath.Join(tmp, refinedTable), &receipt); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(tmp, "citation.json"), receipt.Bytes(), 0600); err != nil {
		return err
	}
	if err = publishRefined(tmp, out); err != nil {
		return err
	}
	_, err = w.Write(receipt.Bytes())
	return err
}

func pinnedFile(path, pin string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != pin {
		return nil, fmt.Errorf("판본 검증 실패: %s", filepath.Base(path))
	}
	return b, nil
}

func receiveRegional(root, out string, w io.Writer) error {
	dir := filepath.Join(root, "releases", "2024.0")
	m, err := pinnedFile(filepath.Join(dir, "release-manifest.json"), "8b70241a5c6f7a097807b51a2ddd3efa24532d8681fcd5f6d2b1ea68d5098e2b")
	if err != nil {
		return err
	}
	var manifest struct {
		Identity  string `json:"release_identity"`
		Artifacts []struct{ Path, SHA256 string }
	}
	if json.Unmarshal(m, &manifest) != nil || manifest.Identity != regionalEdition {
		return fmt.Errorf("판 불일치")
	}
	pins := map[string]string{}
	for _, a := range manifest.Artifacts {
		pins[a.Path] = a.SHA256
	}
	read := func(name string) ([]byte, error) { return pinnedFile(filepath.Join(dir, name), pins[name]) }
	const table = "data/regional-baseline-v0.csv"
	data, err := read(table)
	if err != nil {
		return err
	}
	evidence, err := read("evidence/consumer-evidence.json")
	if err != nil {
		return err
	}
	var info struct {
		Rights  json.RawMessage
		Sources json.RawMessage `json:"source_citations"`
	}
	if err = json.Unmarshal(evidence, &info); err != nil {
		return err
	}
	// Publish only complete bytes, without replacing an existing file.
	f, err := os.CreateTemp(filepath.Dir(out), ".regional-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Link(f.Name(), out); err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(map[string]any{"release_identity": manifest.Identity, "reference_year": 2024, "sha256": pins[table], "source_citations": info.Sources, "rights": info.Rights})
}
