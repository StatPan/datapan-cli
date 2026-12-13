package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	healthStaticUsage          = "usage: datapan health observe --plan PATH --plan-sha256 SHA --shard-index N (0..7)"
	healthStaticPlanVersion    = "datapan.health-runtime-observation-plan.v1"
	healthStaticReceiptVersion = "datapan.health-static-observation.v1"
	healthStaticHost           = "apis.data.go.kr"
	healthStaticCredentialEnv  = "DATAPAN_DATA_GO_KR_SERVICE_KEY"
	healthStaticPlanMaxBytes   = 32 << 10
	healthStaticTimeout        = 10 * time.Second
)

// These SHA-256 pins cover each entire canonical one-member array, including
// the hrop/dataset/raw-operation/CLI identities, exact case-sensitive host and
// path, credential policy, request budget, timeout, and both safe parameters.
// Source: StatPan/datapan-registry@dce8f2c73008fea5500e9604a2a6b39db13aa659,
// reports/health-runtime-observation-plan.v1.json. A plan or manifest can rotate
// without changing the pins, but a membership change requires separate review.
var healthStaticMembership = [...]string{
	"5de65711fc8e137fa61aa094f359df5c7a7a504ea2a46e78a753e831004fbaf1",
	"9d5cef28735d662472a39ad1fbf6399ba93ddc6d542bab3998d63229e6061a36",
	"ca79bece32667328f1aa7d56a07af3e97f892a417c6c4d6741c272e72073d569",
	"c9549c3a18b5533e4e793ba852362eb4663e9e1593898d407f7104e52614ad05",
	"e3864d184a163892eeb286217b389807593dac122de012cc7ac42d841ad96195",
	"c50208f8dfcd5410c8955b760e3bf73a9707a77b108f90b49de4e0c114f555d5",
	"ff8da00e0f9175a066d207377a00e83d4f1a9c5572122f87e0cc6de843915db7",
	"a0c4b8a1e3741d2338411994de82dbf5d7007c4f4a029641ef8410ff0520ba79",
}

var errHealthStaticPlan = errors.New("health observation plan is invalid or does not match reviewed membership")

// Private child ABI. Health verifies manifest binding and uses the plan digest
// and shard membership below to bind this evidence into its own timed receipt.
type healthStaticObservation struct {
	SchemaVersion    string `json:"schema_version"`
	PlanSHA256       string `json:"plan_sha256"`
	ShardIndex       int    `json:"shard_index"`
	MembershipDigest string `json:"membership_digest"`
	RequestStarted   bool   `json:"request_started"`
	ResponseObserved bool   `json:"response_observed"`
	TerminalState    string `json:"terminal_state"`
}

func (a app) healthStaticObserve(args []string) int {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h")) ||
		(len(args) == 2 && args[0] == "observe" && (args[1] == "--help" || args[1] == "-h")) {
		_, _ = a.stdout.Write([]byte(healthStaticUsage + "\n"))
		return exitOK
	}
	if len(args) != 7 || args[0] != "observe" {
		return a.fail(exitUsage, "%s", healthStaticUsage)
	}
	flags := make(map[string]string, 3)
	for i := 1; i < len(args); i += 2 {
		name, value := args[i], args[i+1]
		if (name != "--plan" && name != "--plan-sha256" && name != "--shard-index") ||
			flags[name] != "" || value == "" || strings.HasPrefix(value, "--") {
			return a.fail(exitUsage, "%s", healthStaticUsage)
		}
		flags[name] = value
	}
	indexText := flags["--shard-index"]
	if len(indexText) != 1 || indexText[0] < '0' || indexText[0] >= '0'+byte(len(healthStaticMembership)) {
		return a.fail(exitUsage, "%s", healthStaticUsage)
	}
	index := int(indexText[0] - '0')
	planSHA := flags["--plan-sha256"]
	path, err := loadHealthStaticPlan(flags["--plan"], planSHA, index)
	if err != nil {
		return a.fail(exitUsage, "%s", errHealthStaticPlan)
	}

	// This dispatch bypasses dotenv, Registry install state, and keychain. Do
	// not look up any env value until all eight members have been validated.
	env := a.env
	if env == nil {
		env = RealEnv{}
	}
	key, keySet := env.LookupEnv(healthStaticCredentialEnv)
	key = strings.TrimSpace(key)
	if !keySet || len(key) == 0 || len(key) > 4096 {
		return a.fail(exitUsage, "health observation requires a valid service key in %s", healthStaticCredentialEnv)
	}
	// The portal supplies encoded and decoded forms. Interpret percent escapes
	// once (without treating literal '+' as space), then encode a single value.
	if decoded, err := url.PathUnescape(key); err == nil {
		key = decoded
	}
	for _, r := range key {
		if r < '!' || r > '~' {
			return a.fail(exitUsage, "health observation requires a valid service key in %s", healthStaticCredentialEnv)
		}
	}

	endpoint := url.URL{Scheme: "https", Host: healthStaticHost, Path: path}
	// One shard and one dispatch; the Health caller serializes and paces
	// separate invocations, which do not share CLI process state.
	response, err := executeHealthHTTPRequest(context.Background(), a.http, healthHTTPRequestShape{
		Protocol: healthHTTPREST, PublicTargetOnly: true, ReadOnly: true,
		Method: http.MethodGet, Endpoint: endpoint.String(),
		Query:         url.Values{"serviceKey": {key}, "pageNo": {"1"}, "numOfRows": {"1"}},
		RequestBudget: 1, Timeout: healthStaticTimeout,
		MaxRequestBytes: 16 << 10, MaxResponseBytes: healthTransportMaxBytes,
	})
	if err != nil || !healthStaticProviderVerified(response, index) {
		return a.fail(exitRequest, "health observation did not verify provider success")
	}
	receipt := healthStaticObservation{
		SchemaVersion: healthStaticReceiptVersion, PlanSHA256: planSHA, ShardIndex: index,
		MembershipDigest: healthStaticMembership[index], RequestStarted: true,
		ResponseObserved: true, TerminalState: "verified",
	}
	if err := json.NewEncoder(a.stdout).Encode(receipt); err != nil {
		return a.fail(exitRequest, "health observation could not write receipt")
	}
	return exitOK
}

func loadHealthStaticPlan(path, digest string, selected int) (string, error) {
	if !healthStaticHex(digest, 64) || path == "" || len(path) > 4096 || strings.ContainsAny(path, "\x00\r\n") {
		return "", errHealthStaticPlan
	}
	data, err := readBoundedFile(path, healthStaticPlanMaxBytes)
	if err != nil || healthStaticSHA256(data) != digest || !utf8.Valid(data) ||
		preflightHealthJSONWithLimits(data, 4096, 0, true) != nil {
		return "", errHealthStaticPlan
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var plan map[string]any
	if decoder.Decode(&plan) != nil || len(plan) != 9 || plan["schema_version"] != healthStaticPlanVersion ||
		plan["authority"] != "datapan-registry" || !healthStaticHex(plan["registry_revision"], 40) ||
		!healthStaticPlanMetadata(plan) {
		return "", errHealthStaticPlan
	}

	shards, ok := plan["shards"].([]any)
	if !ok || len(shards) != len(healthStaticMembership) || selected < 0 || selected >= len(shards) {
		return "", errHealthStaticPlan
	}
	var selectedPath string
	for index, value := range shards {
		shard, _ := value.(map[string]any)
		pin := healthStaticMembership[index]
		if len(shard) != 4 || shard["index"] != json.Number(strconv.Itoa(index)) ||
			shard["operation_count"] != json.Number("1") || shard["membership_digest"] != pin {
			return "", errHealthStaticPlan
		}
		members, ok := shard["members"].([]any)
		if !ok || len(members) != 1 {
			return "", errHealthStaticPlan
		}
		// Maps encode using sorted keys. The pinned member strings contain no
		// U+2028/U+2029; disabling HTML escaping matches Registry's UTF-8 JSON.
		var canonical bytes.Buffer
		encoder := json.NewEncoder(&canonical)
		encoder.SetEscapeHTML(false)
		if encoder.Encode(members) != nil || healthStaticSHA256(bytes.TrimSuffix(canonical.Bytes(), []byte{'\n'})) != pin {
			return "", errHealthStaticPlan
		}
		if index == selected {
			member, _ := members[0].(map[string]any)
			endpoint, _ := member["endpoint"].(map[string]any)
			selectedPath, _ = endpoint["path"].(string)
			if endpoint["host"] != healthStaticHost || !strings.HasPrefix(selectedPath, "/") {
				return "", errHealthStaticPlan
			}
		}
	}
	return selectedPath, nil
}

func healthStaticPlanMetadata(plan map[string]any) bool {
	generatedAt, _ := plan["generated_at"].(string)
	if _, err := time.Parse(time.RFC3339, generatedAt); err != nil {
		return false
	}
	source, _ := plan["source_registry"].(map[string]any)
	manifest, _ := plan["manifest_binding"].(map[string]any)
	selection, _ := plan["selection_policy"].(map[string]any)
	summary, _ := plan["summary"].(map[string]any)
	excluded, _ := manifest["excluded_fields"].([]any)
	count := json.Number(strconv.Itoa(len(healthStaticMembership)))
	return len(source) == 2 && source["path"] == "data/data-go-kr.registry.json" && healthStaticHex(source["sha256"], 64) &&
		len(manifest) == 3 && manifest["path"] == "manifest.json" && healthStaticHex(manifest["sha256"], 64) &&
		len(excluded) == 2 && excluded[0] == "bytes" && excluded[1] == "sha256" &&
		len(selection) == 3 && selection["path"] == "policy/health-runtime-observation-selection.json" &&
		selection["selection_id"] == "data-go-kr-gateway-eight-shard-v1" && healthStaticHex(selection["sha256"], 64) &&
		len(summary) == 2 && summary["shards"] == count && summary["members"] == count
}

func healthStaticHex(value any, size int) bool {
	text, ok := value.(string)
	if !ok || len(text) != size || text != strings.ToLower(text) {
		return false
	}
	_, err := hex.DecodeString(text)
	return err == nil
}

func healthStaticSHA256(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
