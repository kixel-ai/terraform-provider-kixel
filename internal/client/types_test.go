package client

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestWireValuesVerbatim(t *testing.T) {
	const jwk = `{"y":"y","kty":"EC","x":"x","alg":"ES256"}`
	const timestamp = "2026-01-01T00:00:00.123400+00:00"
	var key SigningKey
	if err := json.Unmarshal([]byte(`{"publicKey":`+jwk+`,"createdAt":"`+timestamp+`"}`), &key); err != nil {
		t.Fatal(err)
	}
	if string(key.PublicKey) != jwk || key.CreatedAt != timestamp {
		t.Fatalf("decoded %s, %s", key.PublicKey, key.CreatedAt)
	}
	data, err := json.Marshal(key)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"publicKey":`+jwk)) || !bytes.Contains(data, []byte(`"createdAt":"`+timestamp+`"`)) {
		t.Fatalf("re-encoded %s", data)
	}
}

func TestMergePatch(t *testing.T) {
	for _, tc := range []struct {
		body any
		want string
	}{
		{SessionLimitsPatch{}, `{}`},
		{SessionLimitsPatch{Token: SetPtr[int64](nil)}, `{"token":null}`},
		{SessionLimitsPatch{Token: Set(int64(1))}, `{"token":1}`},
		{BillingSettingsPatch{BillingContact: SetPtr[string](nil)}, `{"billingContact":null}`},
		{KeyPatch{Enabled: Set(false)}, `{"enabled":false}`},
		{RecordingRulePatch{Prefix: Set("")}, `{"prefix":""}`},
		{WebhookPatch{Events: Set([]string{"recording.ready"})}, `{"events":["recording.ready"]}`},
	} {
		data, err := json.Marshal(tc.body)
		if err != nil || string(data) != tc.want {
			t.Errorf("%T: got %s, %v, want %s", tc.body, data, err, tc.want)
		}
	}
}
