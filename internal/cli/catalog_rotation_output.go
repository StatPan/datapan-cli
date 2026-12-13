package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/StatPan/datapan-cli/internal/datago"
)

type rotationReceipt struct {
	Schema          string                  `json:"schema_version"`
	Context         rotationContext         `json:"context"`
	PlanDigest      string                  `json:"plan_digest"`
	VerificationSHA string                  `json:"verification_sha256"`
	Results         []rotationReceiptResult `json:"results"`
}

type rotationReceiptResult struct {
	ResultIndex      int      `json:"result_index"`
	OpID             string   `json:"op_id"`
	BindingKind      string   `json:"binding_kind"`
	EvidenceRefs     []string `json:"evidence_refs"`
	PlanDigest       string   `json:"plan_digest"`
	Dispatched       bool     `json:"dispatched"`
	UsedParamsDigest string   `json:"used_params_digest,omitempty"`
}

func rotationOutputPaths(registry, report, receipt string) (string, string, error) {
	registryRoot, batchDir := catalogAssertionLayout(registry)
	if batchDir == "" {
		return "", "", errRotationBinding
	}
	registryRoot, err := filepath.Abs(registryRoot)
	if err != nil {
		return "", "", err
	}
	registryRoot, err = filepath.EvalSymlinks(registryRoot)
	if err != nil {
		return "", "", err
	}
	shard := filepath.Join(registryRoot, filepath.FromSlash(batchDir))
	resolve := func(path string) (string, error) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
		if err != nil {
			return "", err
		}
		path = filepath.Join(parent, filepath.Base(abs))
		if rel, err := filepath.Rel(registryRoot, path); err == nil && filepath.IsLocal(rel) && !strings.EqualFold(parent, shard) {
			return "", errors.New("rotation output cannot modify canonical layout")
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("rotation output must not exist")
		}
		return path, nil
	}
	left, err := resolve(report)
	if err != nil {
		return "", "", err
	}
	right, err := resolve(receipt)
	if err != nil || strings.EqualFold(left, right) {
		return "", "", errors.New("rotation outputs must be distinct new files")
	}
	return left, right, nil
}

func writeRotationEvidence(reportPath, receiptPath string, report datago.VerificationReport, receipt rotationReceipt) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	receipt.VerificationSHA = catalogScopeSHA(data)
	proof, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	if err := writeRotationNewFile(reportPath, data); err != nil {
		return err
	}
	// Commit the receipt last: a report alone is never admissible rotation evidence.
	return writeRotationNewFile(receiptPath, append(proof, '\n'))
}

func writeRotationNewFile(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".datapan-rotation-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// Publish complete bytes atomically without replacing any existing path.
	return os.Link(file.Name(), path)
}
