package cli

import (
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/StatPan/datapan-cli/internal/datago"
)

func TestResponseValueBoundaries(t *testing.T) {
	const key = "sample+token/x="
	const body = `{"rows":[{"message":"pre-sample+token/x=","url":"sample+token/x=-suffix","a":9007199254740993,"a":1.10,"b":"sample\u002btoken\/x="}]}`
	e, err := redactResponseEnvelope(datago.ResponseEnvelope{OK: true, Body: body, URL: "https://example.test/?id=sample%2btoken%2fx%3d", ContentType: `text/plain; label=sample\u002btoken\/x=`}, key)
	if err != nil || e.Body != strings.NewReplacer(key, "REDACTED", `sample\u002btoken\/x=`, "REDACTED").Replace(body) || e.Redactions != 5 || strings.Contains(e.URL+e.ContentType, "sample") {
		t.Fatal("incorrect redaction or unrelated data changed")
	}
	if b, err := checkedReceipt(map[string]string{"extra": key}, key); err == nil || b != nil {
		t.Fatal("unchecked receipt")
	}
	if redactCredentialText("failed: "+key, "sample%2Btoken%2Fx%3D") != "failed: REDACTED" {
		t.Error("decoded diagnostic")
	}
}

func TestCredentialComparison(t *testing.T) {
	const plain = "sample+token/x="
	const control = `{"rows":["sample token/x=","sample+Token/x=","앞sample+token/x=","sample+token/x=9",1.10,9007199254740993]}`
	for _, key := range []string{plain, url.QueryEscape(plain)} {
		for i := 0; i <= len(plain); i++ {
			value := plain[:i] + url.QueryEscape(url.QueryEscape(plain[i:]))
			e, err := redactResponseEnvelope(datago.ResponseEnvelope{OK: true, Body: `{"data":["` + value + `"]}`, Message: "error: " + value + " " + value}, key)
			if err != nil || e.Body != `{"data":["REDACTED"]}` || (e.Message != "REDACTED" && e.Message != "error: REDACTED REDACTED") || e.Redactions != 3 {
				t.Fatal("credential comparison or count failed")
			}
			if data, err := checkedReceipt(map[string]string{"note": "x " + value}, key); err == nil || data != nil {
				t.Fatal("unsafe receipt")
			}
		}
		e, err := redactResponseEnvelope(datago.ResponseEnvelope{OK: true, Body: control}, key)
		if err != nil || e.Body != control || e.Redactions != 0 {
			t.Fatal("unrelated data changed")
		}
	}
}

func TestOutputProtection(t *testing.T) {
	const key = "sample+token/x="
	const encoded = "sample%2Btoken%2Fx%3D"
	const escaped = `sample\u002btoken\/x=`
	const body = `{"data":[{"a":"` + key + `","b":"` + encoded + `","c":"` + escaped + `"}]}`
	commands := [][]string{{"get", "999"},
		{"get", "999", "--json"},
		{"call", "999", "--json"},
		{"save", "999", "--output", "a.csv", "--json"},
		{"save", "999", "--format", "json", "--output", "a.json"},
		{"export", "--format", "csv", "999"},
		{"export", "--format", "json", "999", "--json"},
		{"sync", "999", "--output-dir", "cache", "--json"}}
	for _, mode := range []string{"success", "escaped-only", "header-only", "xml-attribute", "provider-error", "transport-error", "binary", "generation"} {
		t.Run(mode, func(t *testing.T) {
			success := mode == "success" || mode == "escaped-only" || mode == "header-only"
			unsafe := mode == "binary"
			t.Chdir(t.TempDir())
			if err := os.WriteFile("registry.json", []byte(`[{"id":"999","title":"Synthetic","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://apis.data.go.kr/test/list"}]}]`), 0600); err != nil {
				t.Fatal(err)
			}
			env := fakeEnv{"DATAPAN_REGISTRY_PATH": "registry.json", "DATA_PORTAL_API_KEY": key}
			cases := commands
			wantCalls := 1
			if mode == "generation" {
				wantCalls = 0
				cases = [][]string{{"curl", "999"},
					{"export", "--format", "postman", "999"},
					{"export", "--format", "openapi", "999"},
					{"codegen", "go", "999"},
					{"codegen", "node", "999"},
					{"codegen", "python", "999"}}
			}
			check := func(label, s string) {
				t.Helper()
				for _, v := range []string{key, encoded, escaped, strings.ReplaceAll(escaped, `\`, `\\`)} {
					if strings.Contains(s, v) {
						t.Errorf("%s retained synthetic value", label)
					}
				}
				if newKeyFilter(key).contains(s) {
					t.Errorf("%s retained the key in another spelling", label)
				}
			}
			for _, args := range cases {
				calls := 0
				client := roundTripFunc(func(*http.Request) (*http.Response, error) {
					calls++
					status, data := 200, body
					switch mode {
					case "escaped-only":
						data = `{"data":[{"a":"` + escaped + `"}]}`
					case "header-only":
						data = `{"data":[{"a":"ok"}]}`
					case "xml-attribute":
						data = `<row a="sample&#43;token/x="/>`
					case "provider-error":
						status, data = 403, `{"error":"denied `+key+`"}`
					case "transport-error":
						return nil, errors.New("failed " + encoded + " " + escaped)
					case "binary":
						data = "\x00" + key
					}
					resp := pacedTestResponse(status, data, "")
					if mode == "escaped-only" {
						resp.Header.Set("Content-Type", "application/json")
					} else if mode == "xml-attribute" {
						resp.Header.Set("Content-Type", "application/xml")
					} else {
						resp.Header.Set("Content-Type", "application/json; note="+key)
					}
					return resp, nil
				})
				code, out, log := runTest(args, env, client)
				check(args[0]+" stdout", out)
				check(args[0]+" stderr", log)
				if (code == 0) != (success || mode == "generation" || mode == "xml-attribute" && args[0] != "save" && args[0] != "export" && args[0] != "sync") || calls != wantCalls {
					t.Errorf("%v code=%d calls=%d", args, code, calls)
				}
				if unsafe && !strings.Contains(out+log, "가릴 수 없어") {
					t.Errorf("%v missing refusal reason", args)
				}
			}
			files := 0
			err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() || path == "registry.json" {
					return nil
				}
				files++
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				check(path, string(data))
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if success && files != 7 || unsafe && files != 0 {
				t.Errorf("unexpected file count %d", files)
			}
			t.Logf("commands=%d streams=%d files=%d", len(cases), 2*len(cases), files)
		})
	}
}

func TestXMLResponseRedaction(t *testing.T) {
	const key = "sample+token/x="
	for _, value := range []string{key, "sample&#43;token/x=", "sample&#x2B;token/x=", "<![CDATA[" + key + "]]>"} {
		e, err := redactResponseEnvelope(datago.ResponseEnvelope{OK: true, Body: "<r><a>" + value + "</a><b>&amp;</b></r>"}, key)
		if err != nil || e.Body != "<r><a>REDACTED</a><b>&amp;</b></r>" || e.Redactions != 1 {
			t.Fatal("XML redaction or preservation failed")
		}
	}
	if _, err := redactResponseEnvelope(datago.ResponseEnvelope{OK: true, Body: "<r>sample<![CDATA[+token/x=]]></r>"}, key); err == nil {
		t.Fatal("ambiguous XML accepted")
	}
}

func TestCatalogOutputProtection(t *testing.T) {
	const key = "syntheticCatalogOnly"
	path := filepath.Join(t.TempDir(), "registry.json")
	calls := 0
	client := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Query().Get("serviceKey") != key {
			t.Fatal("missing test credential")
		}
		return pacedTestResponse(200, `{"currentCount":1,"totalCount":1,"data":[{"list_id":"999","list_title":"Synthetic","desc":"`+key+`","end_point_url":"https://example.test/api"}]}`, ""), nil
	})
	code, out, diag := runTest([]string{"catalog", "import", "data-go-kr", "--output", path, "--json", "--retries", "0"}, fakeEnv{"DATA_PORTAL_API_KEY": key}, client)
	_, err := os.Stat(path)
	if calls != 1 || code != exitRequest || !os.IsNotExist(err) || strings.Contains(out+diag, key) || !strings.Contains(out+diag, "인증키") {
		t.Fatalf("calls=%d code=%d stat=%v", calls, code, err)
	}
}
