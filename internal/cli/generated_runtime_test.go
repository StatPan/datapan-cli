package cli

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/StatPan/datapan-cli/internal/datago"
)

// Exercise the emitted clients, not substitutes for their HTTP implementations.
func TestGeneratedClientRuntime(t *testing.T) {
	const key = "syntheticRuntimeOnly"
	var requests, valid atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer target.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Query().Get("serviceKey") == key && r.Referer() == "" {
			valid.Add(1)
		}
		switch r.URL.Path {
		case "/ok":
			fmt.Fprint(w, "received")
		case "/http":
			http.Redirect(w, r, target.URL+"/follow", 302)
		case "/https":
			http.Redirect(w, r, "https://"+r.Host+"/follow", 302)
		default:
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	write := func(name, source string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("root.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})))
	plan := curlExportPlan{Operation: datago.Operation{Name: "list", Endpoint: server.URL + "/ok"}, EnvVar: "TEST_KEY", PublicParams: map[string]string{}}
	write("client.go", goClientForPlan(plan, "main"))
	write("main.go", fmt.Sprintf(`package main
import ("context";"crypto/tls";"crypto/x509";"fmt";"net/http";"os")
func main(){
 cert,_:=os.ReadFile("root.pem"); roots:=x509.NewCertPool(); if !roots.AppendCertsFromPEM(cert){panic("certificate")}
 c:=New(os.Getenv("TEST_KEY")); c.BaseURL=os.Args[1]
 c.HTTPClient=&http.Client{Transport:&http.Transport{TLSClientConfig:&tls.Config{RootCAs:roots}}}
 body,err:=c.%s(context.Background(),nil)
 if err!=nil {fmt.Fprintln(os.Stderr,err);os.Exit(1)}
 fmt.Print(string(body))
}`, goFunctionName(plan)))
	write("main.py", pythonClientForPlan(plan)+fmt.Sprintf(`
import sys, os
print(DatapanClient(os.environ['TEST_KEY'], sys.argv[1]).%s().decode())
`, pythonFunctionName(plan)))
	write("main.cjs", nodeClientForPlan(plan)+fmt.Sprintf(`
new DatapanClient(process.env.TEST_KEY, {baseURL: process.argv[2]}).%s().then(console.log).catch(e=>{console.error(e);process.exitCode=1});
`, nodeFunctionName(plan)))
	binary := filepath.Join(dir, "runner.exe")
	build := exec.Command("go", "build", "-o", binary, "main.go", "client.go")
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	root := filepath.Join(dir, "root.pem")
	python, err := exec.LookPath("python")
	if err != nil {
		python = "python3"
	}
	for _, runner := range []struct {
		name string
		argv []string
	}{{"go", []string{binary}}, {"python", []string{python, "-I", "main.py"}}, {"node", []string{"node", "main.cjs"}}} {
		for _, path := range []string{"ok", "http", "https"} {
			t.Run(runner.name+"/"+path, func(t *testing.T) {
				requests.Store(0)
				valid.Store(0)
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, runner.argv[0], append(runner.argv[1:], server.URL+"/"+path)...)
				cmd.Dir = dir
				cmd.Env = []string{"TEST_KEY=" + key, "SSL_CERT_FILE=" + root, "NODE_EXTRA_CA_CERTS=" + root, "NO_PROXY=*", "PATH=" + os.Getenv("PATH")}
				out, err := cmd.CombinedOutput()
				if strings.Contains(string(out), key) {
					t.Fatal("credential in process output")
				}
				if requests.Load() != 1 || valid.Load() != 1 {
					t.Fatalf("requests=%d valid=%d err=%v %s", requests.Load(), valid.Load(), err, out)
				}
				if path == "ok" {
					if err != nil || strings.TrimSpace(string(out)) != "received" {
						t.Fatalf("normal: %v %s", err, out)
					}
				} else if ctx.Err() != nil || cmd.ProcessState.ExitCode() != 1 || len(out) == 0 {
					t.Fatalf("expected redirect error: %v %s", err, out)
				}
			})
		}
	}
}
