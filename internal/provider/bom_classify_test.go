package provider

import "testing"

// Provider status checks must read JSON that starts with a byte-order mark.
func TestProviderClassifiersIgnoreByteOrderMark(t *testing.T) {
	const bom = "\ufeff"
	if ok, semantic, _, status := myHomeClassifyResponse(200, "text/html", []byte(bom+`{"code":"30","msg":"SERVICE KEY IS NOT REGISTERED ERROR."}`)); ok || semantic != "provider_error" || status == nil || status.Code != "30" {
		t.Fatalf("myhome: ok=%v semantic=%s status=%+v", ok, semantic, status)
	}
	if ok, semantic, _, status := folkClassifyResponse(200, "application/json", []byte(bom+`{"result_code":500,"message":"error"}`)); ok || semantic != "provider_error" || status == nil || status.Code != "500" {
		t.Fatalf("folk error: ok=%v semantic=%s status=%+v", ok, semantic, status)
	}
	if ok, semantic, _, _ := folkClassifyResponse(200, "application/json", []byte(bom+`{"result_code":200,"message":"ok"}`)); !ok || semantic != "provider_ok" {
		t.Fatalf("folk ok: ok=%v semantic=%s", ok, semantic)
	}
	if got := folkBodyShape([]byte(bom + `{"data":{"total":1,"list":[{"a":1}]}}`)); got != "json_items" {
		t.Fatalf("folk shape: %s", got)
	}
	if status, ok := qnetJSONMessageStatus([]byte(bom + `{"message":"SERVICE KEY IS NOT REGISTERED ERROR."}`)); !ok || status.OK {
		t.Fatalf("qnet: ok=%v status=%+v", ok, status)
	}
}
