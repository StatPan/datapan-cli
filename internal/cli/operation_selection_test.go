package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
)

// Each pair describes the target and alternate operations, in registry order.
// IDs break ranking ties. Swap the pairs across IDs as well as reversing the file.
type selectionPair [2]string

func (p selectionPair) fixture(id string) string {
	op := func(name, scheme string) string {
		endpoint := ""
		if scheme != "none" {
			endpoint = scheme + "://apis.data.go.kr/test/" + id + "/" + name
		}
		return fmt.Sprintf(`{"name":%q,"endpoint":%q}`, name, endpoint)
	}
	return fmt.Sprintf(`{"id":%q,"title":"Synthetic","provider":"data.go.kr","operations":[%s,%s]}`, id, op("target", p[0]), op("other", p[1]))
}

func (p selectionPair) expected(explicit bool) (operation, reason string) {
	switch {
	case p[0] == "https":
		return "target", ""
	case !explicit && p[1] == "https":
		return "other", ""
	case p[0] == "http" || (!explicit && p[1] == "http"):
		return "", errKeyHTTPS.Error()
	default:
		return "", "no callable operation endpoint"
	}
}

func TestOperationSelectionMatrix(t *testing.T) {
	states := []string{"none", "http", "https"}
	var pairs []selectionPair
	for _, a := range states {
		for _, b := range states {
			pairs = append(pairs, selectionPair{a, b})
		}
	}
	for _, first := range pairs {
		for _, second := range pairs {
			for _, reverse := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s-%s/%s-%s/reverse=%t", first[0], first[1], second[0], second[1], reverse), func(t *testing.T) {
					checkSelectionPair(t, first, second, reverse)
				})
			}
		}
	}
}

func checkSelectionPair(t *testing.T, first, second selectionPair, reverse bool) {
	t.Chdir(t.TempDir())
	a, b := first.fixture("991"), second.fixture("992")
	if reverse {
		a, b = b, a
	}
	if err := os.WriteFile("registry.json", []byte("["+a+","+b+"]"), 0600); err != nil {
		t.Fatal(err)
	}
	env := fakeEnv{"DATAPAN_REGISTRY_PATH": "registry.json", "DATA_PORTAL_API_KEY": "synthetic"}
	for _, explicit := range []bool{false, true} {
		op, reason := first.expected(explicit)
		next, nextReason := second.expected(explicit)
		for _, cmd := range []string{"use", "get", "sync", "params", "curl"} {
			for id, pair := range map[string]selectionPair{"991": first, "992": second} {
				target, refusal := pair.expected(true)
				if !explicit && pair[0] == "none" && pair[1] == "http" {
					refusal = errKeyHTTPS.Error()
				}
				checkSelection(t, env, cmd, id, target, refusal, explicit)
			}
		}
		id := "991"
		if op == "" && (next != "" || nextReason == errKeyHTTPS.Error()) {
			id, op, reason = "992", next, nextReason
		}
		for _, cmd := range []string{"try", "try --any"} {
			checkSelection(t, env, cmd, id, op, reason, explicit)
		}
	}
}

func checkSelection(t *testing.T, env fakeEnv, cmd, id, op, reason string, explicit bool) {
	t.Helper()
	args := []string{cmd, id}
	suffix := fmt.Sprintf("%s-%t", id, explicit)
	switch cmd {
	case "try", "try --any":
		args = append(strings.Fields(cmd), "Synthetic")
	case "params":
		args = append(args, "--output", suffix+".json")
	case "sync":
		args = append(args, "--output-dir", "cache-"+suffix)
	}
	if explicit {
		args = append(args, "--operation", "target")
	}
	calls := 0
	mock := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Scheme != "https" || r.URL.Host != "apis.data.go.kr" || r.URL.Path != "/test/"+id+"/"+op {
			t.Fatalf("%v: unexpected destination %s", args, r.URL.Path)
		}
		return pacedTestResponse(200, `{"data":[{"value":1}]}`, ""), nil
	})
	status, out, diag := runTest(append(args, "--json"), env, mock)
	if reason != "" {
		if status == 0 || calls != 0 || !strings.Contains(out+diag, reason) {
			t.Errorf("%v: want refusal %q; status=%d calls=%d output=%s", args, reason, status, calls, out+diag)
		}
		return
	}
	sends := cmd == "get" || cmd == "sync"
	if status != 0 || (sends && calls != 1) || (!sends && calls != 0) {
		t.Fatalf("%v: status=%d calls=%d output=%s", args, status, calls, out+diag)
	}
	if !sends {
		var got struct{ Dataset, Operation string }
		if err := json.Unmarshal([]byte(out), &got); err != nil || got.Dataset != id || got.Operation != op {
			t.Errorf("%v: want %s/%s, got %+v (%v)", args, id, op, got, err)
		}
	}
}
