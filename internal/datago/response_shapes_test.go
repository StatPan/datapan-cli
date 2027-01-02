package datago

import "testing"

// Response shapes that 0.1.49 could not read as a table.
func TestRowsFromJSONCommonShapes(t *testing.T) {
	cases := map[string]struct {
		body string
		rows int
	}{
		// data.go.kr JSON sends an empty page as "items": "", the same as [].
		"items-empty-string":         {`{"response":{"header":{"resultCode":"00"},"body":{"items":"","numOfRows":10,"pageNo":3,"totalCount":2}}}`, 0},
		"items-blank-string":         {`{"response":{"header":{"resultCode":"00"},"body":{"items":"  ","totalCount":0}}}`, 0},
		"items-empty-array":          {`{"response":{"header":{"resultCode":"00"},"body":{"items":[],"totalCount":2}}}`, 0},
		"seoul-rows":                 {`{"TbPublicWifiInfo":{"list_total_count":2,"RESULT":{"CODE":"INFO-000","MESSAGE":"정상 처리되었습니다"},"row":[{"X_SWIFI_MGR_NO":"A"},{"X_SWIFI_MGR_NO":"B"}]}}`, 2},
		"seoul-single-row":           {`{"Svc":{"RESULT":{"CODE":"INFO-000"},"row":{"A":"1"}}}`, 1},
		"bom-json":                   {"\ufeff" + `{"response":{"body":{"items":{"item":[{"v":1}]}}}}`, 1},
		"bom-json-after-space":       {"  \ufeff" + `[{"v":1},{"v":2}]`, 2},
		"envelope-body-with-bom":     {`{"ok":true,"body":"\ufeff{\"data\":[{\"v\":1}]}"}`, 1},
		"envelope-body-items-string": {`{"ok":true,"body":"{\"response\":{\"body\":{\"items\":\"\",\"totalCount\":0}}}"}`, 0},
	}
	for name, c := range cases {
		rows, err := RowsFromJSON([]byte(c.body))
		if err != nil || rows == nil || len(rows) != c.rows {
			t.Errorf("%s: rows=%v err=%v", name, rows, err)
		}
	}
}

// Shapes that must stay "no table": a non-empty string, an unrelated single
// key, and a row list without the Seoul result fields.
func TestRowsFromJSONRejectsLookAlikes(t *testing.T) {
	for name, body := range map[string]string{
		"items-text":         `{"response":{"body":{"items":"none","totalCount":0}}}`,
		"single-key-no-row":  `{"Svc":{"RESULT":{"CODE":"INFO-000"}}}`,
		"row-without-result": `{"Svc":{"row":[{"A":"1"}]}}`,
		"two-service-keys":   `{"A":{"RESULT":{},"row":[{"x":1}]},"B":{"RESULT":{},"row":[{"x":2}]}}`,
		"row-not-objects":    `{"Svc":{"RESULT":{},"row":[1,2]}}`,
		"data-string":        `{"data":""}`,
		"seoul-error-code":   `{"Svc":{"RESULT":{"CODE":"ERROR-500","MESSAGE":"x"},"row":[{"A":"1"}]}}`,
	} {
		if rows, err := RowsFromJSON([]byte(body)); err == nil {
			t.Errorf("%s: expected no table, got %v", name, rows)
		}
	}
}

// A byte-order mark must not hide a provider error code.
func TestClassifyResponseIgnoresByteOrderMark(t *testing.T) {
	ok, semantic, _, status := ClassifyResponse(200, "application/json", []byte("\ufeff"+`{"response":{"header":{"resultCode":"30","resultMsg":"SERVICE ERROR"}}}`))
	if ok || semantic != "provider_error" || status == nil || status.Code != "30" {
		t.Fatalf("ok=%v semantic=%s status=%+v", ok, semantic, status)
	}
	ok, semantic, _, _ = ClassifyResponse(200, "application/json", []byte("\ufeff"+`{"response":{"header":{"resultCode":"00"},"body":{"items":""}}}`))
	if !ok || semantic != "provider_ok" {
		t.Fatalf("ok=%v semantic=%s", ok, semantic)
	}
}

// Provider-specific classifiers must also see through a byte-order mark.
func TestDaejeonSuccessCodeIgnoresByteOrderMark(t *testing.T) {
	endpoint := "https://apis.data.go.kr/6300000/openapi2022/restrnt/getrestrnt"
	body := "\ufeff" + `{"response":{"header":{"resultCode":"C00","resultMsg":"NORMAL SERVICE"},"body":{"items":[]}}}`
	ok, semantic, _, status := ClassifyEndpointResponse(endpoint, 200, "application/json", []byte(body))
	if !ok || semantic != "provider_ok" || status == nil || status.Code != "C00" {
		t.Fatalf("ok=%v semantic=%s status=%+v", ok, semantic, status)
	}
}
