package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/StatPan/datapan-cli/internal/datago"
)

const (
	catalogOperationManifestPath = "reports/data-go-kr/operation-manifest.json"
	catalogBatchName             = "batch-plan.json"
	catalogDataGoSource          = "data_go_kr"
	catalogDataGoProvider        = "data.go.kr"
	catalogBindingUnavailable    = "response_assertion_binding_unavailable"
)

// The producer uses a canonical checkout or a projection in
// .datapan/runtime-freshness/shard-N. A bare --registry file is still a legacy
// input: never search its ancestors or infer contracts from an adjacent file.
type catalogAssertionRegistry struct {
	root               *os.Root
	artifacts          map[string]releaseManifestArtifact
	operations         map[catalogOperationKey]catalogManifestOperation
	canonical          map[catalogOperationKey]datago.Spec
	batch              *catalogFreshnessBatch
	provenanceBatch    bool
	ready              bool
	requiredness       catalogRequirednessIndex
	requirednessScopes map[catalogOperationKey]string
	rotationProjection map[catalogOperationKey]string
}

type catalogOperationKey struct {
	dataset, upstream string
}

type catalogManifestOperation struct {
	ID         string `json:"operation_id"`
	Protocol   string `json:"protocol"`
	Provenance struct {
		Provider string `json:"provider"`
		System   string `json:"source_system"`
		Dataset  string `json:"dataset_id"`
		Name     string `json:"operation_name"`
		Upstream string `json:"upstream_operation_key"`
	} `json:"provenance"`
	Transport struct {
		Endpoint string `json:"endpoint"`
		Method   string `json:"method"`
	} `json:"transport"`
}

type catalogFreshnessBatch struct {
	SchemaVersion string          `json:"schema_version"`
	Registry      string          `json:"registry"`
	Selection     json.RawMessage `json:"selection"`
	Snapshot      struct {
		Source    string `json:"source_sha256"`
		Operation string `json:"operation_manifest_sha256"`
	} `json:"registry_snapshot"`
	Operations []struct {
		Identity string                              `json:"identity_key"`
		Dataset  string                              `json:"dataset_id"`
		Name     string                              `json:"operation"`
		Upstream string                              `json:"operation_seq"`
		Binding  *datago.VerificationContractBinding `json:"contract_binding"`
	} `json:"operations"`
}

func openCatalogAssertionRegistry(registryPath string, candidates []datago.VerificationCandidate) *catalogAssertionRegistry {
	return openCatalogAssertionRegistryWithProjection(registryPath, candidates, nil, "")
}

func openCatalogAssertionRegistryWithProjection(registryPath string, candidates []datago.VerificationCandidate, projection map[catalogOperationKey]string, batchSHA string) *catalogAssertionRegistry {
	rootPath, batchDir := catalogAssertionLayout(registryPath)
	if rootPath == "" {
		return nil
	}
	registry := &catalogAssertionRegistry{rotationProjection: projection}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return registry
	}
	registry.root = root
	if batchDir != "" {
		// Even an unlisted or unreadable sidecar is evidence that the shard
		// should not be treated as an unbound legacy Registry.
		_, err := root.Lstat(filepath.FromSlash(catalogRequirednessPath))
		registry.provenanceBatch = !errors.Is(err, os.ErrNotExist)
	}
	metadata, err := registry.read("manifest.json", healthOperationPlanManifestMaxBytes)
	if err != nil || preflightHealthReleaseManifestJSON(metadata) != nil {
		return registry
	}
	var manifest releaseManifest
	if json.Unmarshal(metadata, &manifest) != nil || manifest.SchemaVersion != "datapan.release-manifest.v1" || manifest.SourceRegistry != healthOperationPlanSourceRegistryPath {
		return registry
	}
	registry.artifacts, err = datapanRegistryUniqueManifestArtifacts(manifest)
	if err != nil {
		return registry
	}
	if _, declared := registry.artifacts[catalogRequirednessPath]; batchDir != "" && declared {
		registry.provenanceBatch = true
	}
	source := registry.artifacts[manifest.SourceRegistry]
	operations := registry.artifacts[catalogOperationManifestPath]
	if source.Kind != "registry" || operations.Kind != "data_go_kr_operation_manifest" {
		return registry
	}
	registry.requiredness = registry.loadRequiredness()
	if batchDir != "" {
		data, err := registry.read(batchDir+"/"+catalogBatchName, 4<<20)
		// In rotation, authenticate the exact bytes parsed below; the local
		// release manifest cannot authenticate a per-run batch on its own.
		if err != nil || projection != nil && (catalogScopeSHA(data) != batchSHA || !rotationStrictJSON(data, 500_000)) {
			return registry
		}
		var batch catalogFreshnessBatch
		if preflightHealthOperationPlanManifestJSON(data) != nil || json.Unmarshal(data, &batch) != nil || batch.SchemaVersion != "datapan.runtime-freshness-batch.v1" || batch.Registry != source.Path || !strings.EqualFold(batch.Snapshot.Source, source.SHA256) || !strings.EqualFold(batch.Snapshot.Operation, operations.SHA256) {
			return registry
		}
		registry.batch = &batch
	}
	// Operation manifests cover the entire Registry, not just this batch.
	const operationManifestMaxTokens = 16_000_000
	data, err := registry.readArtifact(operations, 64<<20)
	var operationManifest struct {
		Schema   string                         `json:"schema_version"`
		Snapshot healthOperationPlanArtifactRef `json:"source_snapshot"`
		Rows     []catalogManifestOperation     `json:"operations"`
	}
	if err != nil || (projection != nil && !rotationStrictJSON(data, operationManifestMaxTokens)) || json.Unmarshal(data, &operationManifest) != nil || operationManifest.Schema != "datapan.data-go-kr-operation-manifest.v1" || !catalogArtifactRefMatches(source, operationManifest.Snapshot) {
		return registry
	}
	wanted := make(map[catalogOperationKey]bool, len(candidates))
	for _, candidate := range candidates {
		if key, ok := catalogCandidateOperationKey(candidate.Spec, candidate.Operation); ok {
			wanted[key] = true
		}
	}
	registry.operations = make(map[catalogOperationKey]catalogManifestOperation)
	for _, row := range operationManifest.Rows {
		key := catalogOperationKey{row.Provenance.Dataset, row.Provenance.Upstream}
		if !wanted[key] {
			continue
		}
		if _, duplicate := registry.operations[key]; duplicate {
			return registry
		}
		registry.operations[key] = row
	}
	// Compare the active candidate with the original Registry operation; the
	// batch plan's source hash alone does not authenticate the projected file.
	registry.canonical, err = registry.selectedCanonicalOperations(source, wanted)
	registry.ready = err == nil
	return registry
}

func catalogAssertionLayout(registryPath string) (root, batchDir string) {
	if registryPath == "" {
		return "", ""
	}
	parent := filepath.Dir(filepath.Clean(registryPath))
	grandparent := filepath.Dir(parent)
	if filepath.Base(registryPath) == "data-go-kr.registry.json" && filepath.Base(parent) == "data" {
		if _, err := os.Lstat(filepath.Join(grandparent, "manifest.json")); !errors.Is(err, os.ErrNotExist) {
			return grandparent, ""
		}
		if _, err := os.Lstat(filepath.Join(grandparent, filepath.FromSlash(catalogOperationManifestPath))); !errors.Is(err, os.ErrNotExist) {
			return grandparent, ""
		}
	}
	name := filepath.Base(parent)
	shard, hasShard := strings.CutPrefix(name, "shard-")
	if _, err := strconv.ParseUint(shard, 10, 32); filepath.Base(registryPath) == "registry.json" && hasShard && err == nil && filepath.Base(grandparent) == "runtime-freshness" && filepath.Base(filepath.Dir(grandparent)) == ".datapan" {
		return filepath.Dir(filepath.Dir(grandparent)), ".datapan/runtime-freshness/" + name
	}
	return "", ""
}

func (r *catalogAssertionRegistry) close() {
	if r != nil && r.root != nil {
		_ = r.root.Close()
	}
}

func (r *catalogAssertionRegistry) read(path string, limit int64) ([]byte, error) {
	relative := filepath.FromSlash(path)
	if info, err := r.root.Stat(relative); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New(catalogBindingUnavailable)
	}
	file, err := r.root.Open(relative)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New(catalogBindingUnavailable)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New(catalogBindingUnavailable)
	}
	return data, nil
}

func (r *catalogAssertionRegistry) readArtifact(a releaseManifestArtifact, limit int64) ([]byte, error) {
	if a.Bytes < 1 || a.Bytes > limit {
		return nil, errors.New(catalogBindingUnavailable)
	}
	data, err := r.read(a.Path, a.Bytes)
	if err != nil || int64(len(data)) != a.Bytes || !healthOperationPlanDigestMatches(a.SHA256, data) {
		return nil, errors.New(catalogBindingUnavailable)
	}
	return data, nil
}

func catalogArtifactRefMatches(a releaseManifestArtifact, ref healthOperationPlanArtifactRef) bool {
	return a.Path != "" && a.Path == ref.Path && a.Bytes == ref.Bytes && strings.EqualFold(a.SHA256, ref.SHA256)
}

func (r *catalogAssertionRegistry) selectedCanonicalOperations(a releaseManifestArtifact, wanted map[catalogOperationKey]bool) (map[catalogOperationKey]datago.Spec, error) {
	if a.Bytes < 1 || a.Bytes > datapanRegistryZipRegistryMaxBytes {
		return nil, errors.New(catalogBindingUnavailable)
	}
	if info, err := r.root.Stat(filepath.FromSlash(a.Path)); err != nil || !info.Mode().IsRegular() || info.Size() != a.Bytes {
		return nil, errors.New(catalogBindingUnavailable)
	}
	file, err := r.root.Open(filepath.FromSlash(a.Path))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() != a.Bytes {
		return nil, errors.New(catalogBindingUnavailable)
	}
	hash := sha256.New()
	limited := &io.LimitedReader{R: file, N: a.Bytes + 1}
	dec := json.NewDecoder(io.TeeReader(limited, hash))
	if token, err := dec.Token(); token != json.Delim('[') || err != nil {
		return nil, errors.New(catalogBindingUnavailable)
	}
	selected := make(map[catalogOperationKey]datago.Spec)
	r.requirednessScopes = make(map[catalogOperationKey]string)
	for dec.More() {
		var raw json.RawMessage
		var spec datago.Spec
		if len(r.requiredness.rows) == 0 && r.rotationProjection == nil {
			if err := dec.Decode(&spec); err != nil {
				return nil, err
			}
		} else {
			if err := dec.Decode(&raw); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(raw, &spec); err != nil {
				return nil, err
			}
		}
		var rotationRows []string
		for i, op := range spec.Operations {
			if key, ok := catalogCandidateOperationKey(spec, op); ok && wanted[key] {
				if _, duplicate := selected[key]; duplicate {
					return nil, errors.New(catalogBindingUnavailable)
				}
				row := spec
				row.Operations = []datago.Operation{op}
				selected[key] = row
				if r.rotationProjection != nil {
					if rotationRows == nil && rotationStrictJSON(raw, 500_000) {
						rotationRows = rotationRowDigests(raw)
					}
					if len(rotationRows) != len(spec.Operations) || rotationRows[i] != r.rotationProjection[key] {
						return nil, errors.New(catalogBindingUnavailable)
					}
				}
				if proof, hasProof := r.requiredness.rows[key]; hasProof {
					r.requirednessScopes[key] = catalogRequirednessScope(raw, i, proof)
				}
			}
		}
	}
	if token, err := dec.Token(); token != json.Delim(']') || err != nil {
		return nil, errors.New(catalogBindingUnavailable)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) || limited.N != 1 || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), a.SHA256) {
		return nil, errors.New(catalogBindingUnavailable)
	}
	return selected, nil
}

func catalogCandidateOperationKey(spec datago.Spec, op datago.Operation) (catalogOperationKey, bool) {
	if spec.ID == "" || spec.Provider != catalogDataGoProvider || op.Source == nil || op.Source.System != catalogDataGoProvider {
		return catalogOperationKey{}, false
	}
	// Match the Registry producer's data.go.kr key selection, not a name or
	// endpoint heuristic. Registry numbers decode into float64 in datago.
	for _, field := range []string{"operation_seq", "operation_declaration_key"} {
		switch value := op.Source.Raw[field].(type) {
		case string:
			if value != "" {
				return catalogOperationKey{spec.ID, value}, true
			}
		case float64:
			if value > 0 && value <= 1<<53 && value == float64(int64(value)) {
				return catalogOperationKey{spec.ID, strconv.FormatInt(int64(value), 10)}, true
			}
		}
	}
	return catalogOperationKey{}, false
}

func (b *catalogFreshnessBatch) binds(key catalogOperationKey, name string) bool {
	if b == nil {
		return true
	}
	identity := catalogDataGoSource + ":" + key.dataset + ":" + key.upstream
	matches := 0
	for _, row := range b.Operations {
		if row.Identity != identity && (row.Dataset != key.dataset || row.Upstream != key.upstream) {
			continue
		}
		matches++
		binding := row.Binding
		if row.Identity != identity || row.Dataset != key.dataset || row.Upstream != key.upstream || row.Name != name || binding == nil || binding.SchemaVersion != "datapan.runtime-freshness-plan-contract-binding.v1" || binding.IdentityKey != identity || binding.SourceID != catalogDataGoSource || binding.DatasetID != key.dataset || binding.OperationKey != key.upstream || !strings.EqualFold(binding.SourceSnapshotSHA256, b.Snapshot.Source) || !strings.EqualFold(binding.OperationManifestSHA256, b.Snapshot.Operation) {
			return false
		}
	}
	return matches == 1
}

func (r *catalogAssertionRegistry) boundOperation(spec datago.Spec, op datago.Operation) (catalogOperationKey, catalogManifestOperation, bool) {
	if r == nil || !r.ready {
		return catalogOperationKey{}, catalogManifestOperation{}, false
	}
	key, ok := catalogCandidateOperationKey(spec, op)
	if !ok {
		return key, catalogManifestOperation{}, false
	}
	operation, found := r.operations[key]
	if !found || !validSHA256Digest(operation.ID) || operation.Provenance.Provider != catalogDataGoProvider || operation.Provenance.System != catalogDataGoProvider || operation.Provenance.Name != op.Name {
		return key, catalogManifestOperation{}, false
	}
	current := spec
	current.Operations = []datago.Operation{op}
	if !reflect.DeepEqual(current, r.canonical[key]) || !r.batch.binds(key, op.Name) || operation.Transport.Endpoint != op.Endpoint {
		return key, catalogManifestOperation{}, false
	}
	return key, operation, true
}

func (r *catalogAssertionRegistry) assertionFor(plan requestPlan) catalogVerifyAssertion {
	if r == nil || plan.Adapter != nil || plan.Spec.Provider != catalogDataGoProvider {
		return catalogVerifyAssertion{}
	}
	unavailable := catalogVerifyAssertion{reason: catalogBindingUnavailable}
	key, operation, ok := r.boundOperation(plan.Spec, plan.Operation)
	if !ok {
		return unavailable
	}
	path := healthOperationResponseAssertionArtifactPathPrefix + operation.ID + ".json"
	artifact, declared := r.artifacts[path]
	if !declared {
		if _, err := r.root.Lstat(filepath.FromSlash(path)); errors.Is(err, os.ErrNotExist) {
			return catalogVerifyAssertion{}
		}
		return unavailable
	}
	if operation.Protocol != "REST" || operation.Transport.Method != "GET" || artifact.Kind != "operation_response_assertion" {
		return unavailable
	}
	identity := healthOperationPlanRecord{
		SourceBinding:     healthOperationPlanSourceBinding{SourceID: catalogDataGoSource, Provider: catalogDataGoProvider},
		OperationIdentity: healthOperationPlanIdentity{OperationID: operation.ID, DatasetID: key.dataset, OperationName: plan.Operation.Name, UpstreamOperationKey: key.upstream, Protocol: operation.Protocol},
	}
	return r.loadAssertion(artifact, identity)
}
