package datago

import (
	"net/url"
	"testing"
)

func TestOfficialOperationRequiresExactCatalogIdentity(t *testing.T) {
	if len(officialHTTPS) != 38 {
		t.Fatalf("reviewed substitutions: %d", len(officialHTTPS))
	}
	for id, target := range officialHTTPS {
		u, err := url.Parse(target)
		if err != nil || u.Scheme != "https" || (u.Host != "apis.data.go.kr" && u.Host != "api.odcloud.kr") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			t.Fatalf("unexpected target for %v", id)
		}
		op := Operation{Name: id.operation, Endpoint: id.source}
		spec := Spec{ID: id.dataset, Operations: []Operation{op}}
		for _, name := range []string{"", id.operation} {
			got, ok := spec.CallOperation(name)
			if !ok || got.Endpoint != target || spec.Operations[0].Endpoint != id.source {
				t.Fatalf("selection or original source changed: %v", id)
			}
		}
		if _, ok := spec.CallOperation("absent"); ok {
			t.Fatal("invented missing operation")
		}
		for _, other := range []endpointIdentity{{"other", id.operation, id.source}, {id.dataset, "other", id.source}, {id.dataset, id.operation, id.source + "/other"}} {
			s := Spec{ID: other.dataset, Operations: []Operation{{Name: other.operation, Endpoint: other.source}}}
			got, ok := s.CallOperation(other.operation)
			source, err := url.Parse(other.source)
			if got.Endpoint != other.source || ok != (err == nil && source.Scheme == "https" && source.Hostname() != "") {
				t.Fatalf("substituted unreviewed identity: %v", other)
			}
		}
	}
}
