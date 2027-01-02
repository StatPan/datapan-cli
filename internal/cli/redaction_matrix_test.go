package cli

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A registered key is masked wherever it appears in a response, in any
// spelling, for every command and every file, while look-alike values and the
// response grammar and table shape survive unchanged.
func TestKeyRedactionMatrix(t *testing.T) {
	const key = "Ab+Cd/Ef=Gh+Ij/Kl" // 17 characters: any embedded copy is masked
	// Same length, one letter differs in case; and the key without its last character.
	controls := []string{"ab+Cd/Ef=Gh+Ij/Kl", "Ab+Cd/Ef=Gh+Ij/K"}
	lowerPercent := strings.NewReplacer("+", "%2b", "/", "%2f", "=", "%3d").Replace(key)
	spellings := map[string]func(format string) string{
		"raw":     func(string) string { return key },
		"encoded": func(string) string { return url.QueryEscape(key) },
		"double":  func(string) string { return url.QueryEscape(url.QueryEscape(key)) },
		"partial": func(string) string { return strings.ReplaceAll(key, "+", "%2B") },
		"escaped": func(format string) string {
			switch {
			case strings.HasPrefix(format, "json"):
				return strings.NewReplacer("+", `\u002b`, "/", `\/`).Replace(key)
			case strings.HasPrefix(format, "xml"):
				return strings.NewReplacer("+", "&#43;", "/", "&#x2F;").Replace(key)
			}
			return lowerPercent
		},
	}
	positions := map[string]func(v, amp string) string{
		"whole":  func(v, _ string) string { return v },
		"front":  func(v, _ string) string { return v + "-tail" },
		"back":   func(v, _ string) string { return "head-" + v },
		"middle": func(v, _ string) string { return "x " + v + " y" },
		"url": func(v, amp string) string {
			return "https://apis.data.go.kr/x?serviceKey=" + v + amp + "pageNo=1"
		},
	}
	bodies := map[string]func(value string) (string, string){
		"json": func(v string) (string, string) {
			return `{"response":{"header":{"resultCode":"00","resultMsg":"NORMAL SERVICE."},"body":{"items":{"item":[{"id":1,"note":"` + v + `","ctl":"` + controls[0] + `"},{"id":2,"note":"` + controls[1] + `","ctl":"plain"}]},"numOfRows":10,"pageNo":1,"totalCount":2}}}`, "application/json"
		},
		"xml": func(v string) (string, string) {
			return `<response><header><resultCode>00</resultCode><resultMsg>NORMAL SERVICE.</resultMsg></header><body><items><item><id>1</id><note>` + v + `</note><ctl>` + controls[0] + `</ctl></item><item><id>2</id><note>` + controls[1] + `</note><ctl>plain</ctl></item></items><numOfRows>10</numOfRows><pageNo>1</pageNo><totalCount>2</totalCount></body></response>`, "application/xml"
		},
		"csv": func(v string) (string, string) {
			return "id,note,ctl\n1," + v + "," + controls[0] + "\n2," + controls[1] + ",plain\n", "text/csv"
		},
		// The key as a field name, an XML attribute and CDATA content.
		"json-name": func(v string) (string, string) {
			return `{"response":{"header":{"resultCode":"00"},"body":{"items":{"item":[{"id":1,"` + v + `":1,"ctl":"` + controls[0] + `"},{"id":2,"note":"` + controls[1] + `","ctl":"plain"}]},"totalCount":2}}}`, "application/json"
		},
		"xml-attr": func(v string) (string, string) {
			return `<response><header><resultCode>00</resultCode></header><body><items><item note="` + v + `" ctl="` + controls[0] + `"><id>1</id></item><item><id>2</id><note>` + controls[1] + `</note></item></items><totalCount>2</totalCount></body></response>`, "application/xml"
		},
		"xml-cdata": func(v string) (string, string) {
			return `<response><header><resultCode>00</resultCode></header><body><items><item><id>1</id><note><![CDATA[` + v + `]]></note><ctl>` + controls[0] + `</ctl></item><item><id>2</id><note>` + controls[1] + `</note></item></items><totalCount>2</totalCount></body></response>`, "application/xml"
		},
		"text": func(v string) (string, string) {
			return "note " + v + "\ncontrol " + controls[0] + " " + controls[1] + "\n", "text/plain"
		},
	}
	commands := [][]string{
		{"get", "999"},
		{"call", "999", "--json"},
		{"save", "999", "--output", "out.csv"},
		{"export", "--format", "json", "999"},
		{"sync", "999", "--output-dir", "cache"},
	}
	forms := []string{key, url.QueryEscape(key), url.QueryEscape(url.QueryEscape(key)), strings.ReplaceAll(key, "+", "%2B"), lowerPercent,
		strings.NewReplacer("+", `\u002b`, "/", `\/`).Replace(key), strings.NewReplacer("+", "&#43;", "/", "&#x2F;").Replace(key)}
	filter := newKeyFilter(key)
	leaked := func(s string) bool {
		for _, f := range forms {
			if strings.Contains(s, f) {
				return true
			}
		}
		return filter.contains(s)
	}
	combos := 0
	for format, body := range bodies {
		for spelling, spell := range spellings {
			for position, place := range positions {
				amp := "&"
				if format == "xml" || format == "xml-attr" {
					amp = "&amp;"
				}
				for _, status := range []int{200, 500} {
					for _, args := range commands {
						combos++
						name := strings.Join([]string{format, spelling, position, http.StatusText(status), args[0]}, "/")
						data, contentType := body(place(spell(format), amp))
						dir := t.TempDir()
						if err := os.WriteFile(filepath.Join(dir, "registry.json"), []byte(`[{"id":"999","title":"Synthetic","provider":"data.go.kr","operations":[{"name":"list","endpoint":"https://apis.data.go.kr/test/list"}]}]`), 0600); err != nil {
							t.Fatal(err)
						}
						env := fakeEnv{"DATAPAN_REGISTRY_PATH": filepath.Join(dir, "registry.json"), "DATA_PORTAL_API_KEY": key}
						calls := 0
						client := roundTripFunc(func(*http.Request) (*http.Response, error) {
							calls++
							resp := pacedTestResponse(status, data, "")
							resp.Header.Set("Content-Type", contentType)
							return resp, nil
						})
						runMatrixCase(t, name, dir, args, env, client, func(code int, out, stderr string) {
							if calls != 1 {
								t.Errorf("%s: calls=%d", name, calls)
							}
							if leaked(out) || leaked(stderr) {
								t.Errorf("%s: key retained in output", name)
							}
							if status == 200 && strings.HasPrefix(format, "json") && code != 0 {
								t.Errorf("%s: code=%d stderr=%q", name, code, stderr)
							}
							// Look-alike values survive on success and error responses alike.
							if args[0] == "get" && (!strings.Contains(out, controls[0]) || !strings.Contains(out, controls[1])) {
								t.Errorf("%s: look-alike values changed", name)
							}
						})
						checkMatrixFiles(t, name, dir, format, status == 200 && args[0] == "sync", leaked, controls)
					}
				}
			}
		}
	}
	if combos != 7*5*5*2*5 {
		t.Fatalf("matrix has %d cases", combos)
	}
	t.Logf("cases=%d", combos)
}

func runMatrixCase(t *testing.T, name, dir string, args []string, env fakeEnv, client HTTPClient, check func(int, string, string)) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(wd); err != nil {
			t.Fatal(err)
		}
	}()
	code, out, stderr := runTest(args, env, client)
	check(code, out, stderr)
}

// Every file is free of the key. A synced response keeps its grammar, the
// look-alike values and its row and column counts.
func checkMatrixFiles(t *testing.T, name, dir, format string, synced bool, leaked func(string) bool, controls []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Base(path) == "registry.json" {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if leaked(string(data)) {
			t.Errorf("%s: key retained in %s", name, filepath.Base(path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !synced {
		return
	}
	// A response that cannot become a table is kept outside the table folder.
	responsePath := filepath.Join(dir, "cache", "response.json")
	if received, _ := filepath.Glob(filepath.Join(dir, "cache.received", "*", "response.json")); len(received) == 1 {
		if _, err := os.Stat(responsePath); err == nil {
			t.Errorf("%s: response stored both as table and received copy", name)
		}
		responsePath = received[0]
	}
	raw, err := os.ReadFile(responsePath)
	if err != nil {
		t.Errorf("%s: no synced response: %v", name, err)
		return
	}
	var envelope struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Errorf("%s: response.json invalid", name)
		return
	}
	body := envelope.Body
	for _, c := range controls {
		if !strings.Contains(body, c) {
			t.Errorf("%s: look-alike value changed in synced body", name)
		}
	}
	switch {
	case strings.HasPrefix(format, "json"):
		var doc struct {
			Response struct {
				Body struct {
					Items struct {
						Item []map[string]any `json:"item"`
					} `json:"items"`
				} `json:"body"`
			} `json:"response"`
		}
		if !json.Valid([]byte(body)) || json.Unmarshal([]byte(body), &doc) != nil || len(doc.Response.Body.Items.Item) != 2 || len(doc.Response.Body.Items.Item[0]) != 3 {
			t.Errorf("%s: JSON grammar or shape changed", name)
		}
		rows, err := os.ReadFile(filepath.Join(dir, "cache", "rows.csv"))
		records, cerr := csv.NewReader(bytes.NewReader(rows)).ReadAll()
		if err != nil || cerr != nil || len(records) != 3 || len(records[0]) != len(records[1]) {
			t.Errorf("%s: rows.csv shape changed: %v %v", name, err, cerr)
		}
	case strings.HasPrefix(format, "xml"):
		d := xml.NewDecoder(strings.NewReader(body))
		items := 0
		for {
			tok, err := d.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("%s: XML grammar broken: %v", name, err)
				break
			}
			if s, ok := tok.(xml.StartElement); ok && s.Name.Local == "item" {
				items++
			}
		}
		if items != 2 {
			t.Errorf("%s: XML items=%d", name, items)
		}
	case format == "csv":
		records, err := csv.NewReader(strings.NewReader(body)).ReadAll()
		if err != nil || len(records) != 3 || len(records[0]) != 3 || len(records[1]) != 3 || len(records[2]) != 3 {
			t.Errorf("%s: CSV shape changed: %v", name, err)
		}
	default:
		if strings.Count(body, "\n") != 2 {
			t.Errorf("%s: text lines changed", name)
		}
	}
}
