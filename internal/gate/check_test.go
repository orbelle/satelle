package gate

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
)

func TestCheckEnvPayloadRequest(t *testing.T) {
	plain := CheckEnv{Item: "sto_1", From: "a", To: "b"}
	if bytes.Contains(plain.Payload(), []byte(`"request"`)) {
		t.Errorf("a workflow check's stdin carries request: %s", plain.Payload())
	}
	withReq := plain
	withReq.Request = &CheckRequest{ID: "req_1", Class: "guarded", Addressee: item.IdentityAddressee([]string{"ada@example.com"}), Body: "B"}
	var got struct {
		ID      string `json:"id"`
		Request struct {
			ID        string         `json:"id"`
			Class     string         `json:"class"`
			Addressee item.Addressee `json:"addressee"`
			Body      string         `json:"body"`
		} `json:"request"`
	}
	if err := json.Unmarshal(withReq.Payload(), &got); err != nil {
		t.Fatal(err)
	}
	r := got.Request
	if got.ID != "sto_1" || r.ID != "req_1" || r.Class != "guarded" || r.Body != "B" || r.Addressee.String() != "ada@example.com" {
		t.Errorf("payload %s", withReq.Payload())
	}
	plainMap, reqMap := map[string]any{}, map[string]any{}
	_ = json.Unmarshal(plain.Payload(), &plainMap)
	_ = json.Unmarshal(withReq.Payload(), &reqMap)
	delete(reqMap, "request")
	a, _ := json.Marshal(plainMap)
	b, _ := json.Marshal(reqMap)
	if !bytes.Equal(a, b) {
		t.Errorf("the request changed the rest of the payload: %s vs %s", a, b)
	}
}
