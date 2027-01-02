package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Complement the byte-level tests: new raw reads and extra reads inside an
// already reviewed function both require an explicit inventory change.
func TestOutputBoundaryInventory(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		"credential.Value":            "auditVerification:3 authAudit:3 buildSyncCache:2 catalogVerify:6 catalogVerifyHealthOperationPlan executeRequest:2 requestPlanWithOptions:6 safeExecutionError",
		"ServiceKey":                  "fetchPublicCatalog",
		"resolveKeyValue":             "catalogImport catalogUpdate catalogVerify resolveKey",
		"credentialForGroup":          "catalogVerify credentialForOperation credentialReadiness",
		"credentialForOperation":      "authAudit requestPlanWithOptions",
		"resolveHealthPlanCredential": "catalogVerifyHealthOperationPlan",
		"FetchDataGoKrOpenDataList":   "fetchPublicCatalog",
		"fetchPublicCatalog":          "catalogImport catalogUpdate",
		"Call":                        "executeRequest",
		"PlanCall":                    "requestPlanWithOptions",
		"Verify":                      "auditVerification catalogProviders:2 catalogVerify providerNextCommands",
		"checkedReceipt":              "sourceCandidateVerify writeCredentialAudit",
		"protectedParams":             "buildSyncCache catalogVerify:2 requestPlanWithOptions:2",
		"redactResponseEnvelope":      "executeRequest:2",
		// Includes sync.Once.Do and request bodies; syntax alone cannot infer receiver types.
		"Do":   "Do Do dataGoKrHTTPClientFromBrowser do downloadBytesDetailed executeHealthHTTPRequest executeRequest healthOperationDocumentEvidenceJSONSchema healthOperationDocumentEvidenceV2JSONSchema healthOperationPlanJSONSchema healthOperationPolicyJSONSchema healthOperationResponseAssertionJSONSchema probeUnadaptedExternal request verifySourceCandidate",
		"Body": "buildHealthHTTPRequest:4 buildSyncCache call closeVerificationResponse:2 do:2 downloadBytesDetailed:2 evaluateHealthNormalizedResponseAssertion:4 evaluateHealthNormalizedResponseBranches:3 executeHealthHTTPRequest:8 executeRequest:2 healthOperationPlanRequestShape healthOperationPlanResponseAssertion healthStaticProviderVerified probeUnadaptedExternal:2 redactResponseEnvelope:12 request:2 responseEnvelopeWithTrust syncConfirmedZero:2 syncCountMismatch syncTableReason validate verificationBodyShape:2 verifySourceCandidate:2",
	}
	observed := map[string][]string{}
	fs := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fs, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			counts := map[string]int{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.SelectorExpr:
					switch x.Sel.Name {
					case "Do", "Verify", "Call", "PlanCall", "FetchDataGoKrOpenDataList", "resolveKeyValue", "credentialForGroup", "credentialForOperation", "resolveHealthPlanCredential", "ServiceKey", "Body":
						counts[x.Sel.Name]++
					case "Value":
						if strings.HasSuffix(strings.ToLower(astName(x.X)), "credential") {
							counts["credential.Value"]++
						}
					}
				case *ast.CallExpr:
					call := astName(x.Fun)
					switch call {
					case "redactResponseEnvelope", "checkedReceipt", "protectedParams", "fetchPublicCatalog":
						counts[call]++
					}
					switch name {
					case "executeRequest", "verifySourceCandidate", "fetchPublicCatalog", "requestPlanWithOptions", "executeHealthHTTPRequest", "auditVerification", "redactResponseEnvelope":
						lower := strings.ToLower(call)
						if strings.Contains(lower, "print") || strings.HasPrefix(lower, "write") || strings.HasPrefix(lower, "log") || call == "Create" || call == "OpenFile" || (call == "Encode" && len(x.Args) > 0) || call == "fail" || call == "Copy" || call == "Output" || call == "Info" || call == "Warn" || call == "Debug" {
							t.Errorf("%s: output %s inside raw boundary", fs.Position(x.Pos()), call)
						}
					}
				}
				return true
			})
			for field, count := range counts {
				entry := name
				if count > 1 {
					entry += ":" + strconv.Itoa(count)
				}
				observed[field] = append(observed[field], entry)
			}
		}
	}
	actual := map[string]string{}
	for field, uses := range observed {
		slices.Sort(uses)
		actual[field] = strings.Join(uses, " ")
	}
	if !maps.Equal(actual, expected) {
		for field, want := range expected {
			if got := actual[field]; got != want {
				t.Errorf("review %s: got %s, want %s", field, got, want)
			}
		}
		for field := range actual {
			if _, ok := expected[field]; !ok {
				t.Errorf("unreviewed %s", field)
			}
		}
	}
}

func astName(x ast.Expr) string {
	switch n := x.(type) {
	case *ast.Ident:
		return n.Name
	case *ast.SelectorExpr:
		return n.Sel.Name
	}
	return ""
}
