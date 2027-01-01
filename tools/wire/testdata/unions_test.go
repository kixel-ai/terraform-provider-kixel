package client

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestGeneratedUnions overlays this file onto internal/client, next to bindings
// for the contract's transforms and for unions.yaml.

func ptr[T any](v T) *T { return &v }

func TestUnionMarshal(t *testing.T) {
	for name, tc := range map[string]struct {
		in   any
		want string // "" expects an error
	}{
		"transform input zero":     {TransformInput{}, `{}`},
		"transform input tag":      {TransformInput{Transcribe: &TransformInputTranscribe{Prefix: ptr("live/")}}, `{"config":{},"kind":"transcribe","prefix":"live/"}`},
		"transform input mismatch": {TransformInput{Transcribe: &TransformInputTranscribe{Kind: "transcode"}}, `{"config":{},"kind":"transcribe"}`},
		"transform zero":           {Transform{}, `{}`},
		"transform unknown kind":   {Transform{Kind: "transcode"}, `{"kind":"transcode"}`},
		"transform two variants":   {Transform{Transcribe: &TransformTranscribe{}, Unknown: json.RawMessage(`{}`)}, ""},
		"patch revision only":      {TransformPatch{Revision: "1"}, `{"revision":"1"}`},
		"patch clears language": {TransformPatch{Revision: "1", Config: Set(TransformConfig{Variant0: &TransformConfig0{Language: SetPtr[string](nil)}})},
			`{"config":{"language":null},"revision":"1"}`},
		"patch clears a list": {TransformPatch{Revision: "1", Config: Set(TransformConfig{Variant0: &TransformConfig0{Keyterms: Set([]string{})}})},
			`{"config":{"keyterms":[]},"revision":"1"}`},
		"patch empty config": {TransformPatch{Revision: "1", Config: Set(TransformConfig{})}, `{"config":{},"revision":"1"}`},

		"one input zero":     {OneInput{}, `{}`},
		"one input":          {OneInput{Circle: &OneInputCircle{Radius: ptr(int64(0))}}, `{"kind":"circle","radius":0}`},
		"two input zero":     {TwoInput{}, `{}`},
		"two input inline":   {TwoInput{Circle: &TwoInputCircle{}}, `{"kind":"circle"}`},
		"two input ref":      {TwoInput{RoundedSquare: &SquareInput{Side: 2}}, `{"kind":"rounded-square","side":2}`},
		"two input both":     {TwoInput{Circle: &TwoInputCircle{}, RoundedSquare: &SquareInput{}}, ""},
		"two both":           {Two{Circle: &TwoCircle{}, Square: &TwoSquare{}}, ""},
		"one config":         {OnePatch{Revision: "1", Config: Set(OneConfig{Variant0: &OneConfig0{Label: SetPtr[string](nil)}})}, `{"config":{"label":null},"revision":"1"}`},
		"two config ref":     {TwoPatch{Revision: "1", Config: Set(TwoConfig{CircleConfig: &CircleConfig{Label: Set("")}})}, `{"config":{"label":""},"revision":"1"}`},
		"two config inline":  {TwoPatch{Revision: "1", Config: Set(TwoConfig{Variant1: &TwoConfig1{Side: Set(int64(0))}})}, `{"config":{"side":0},"revision":"1"}`},
		"two config omitted": {TwoPatch{Revision: "1"}, `{"revision":"1"}`},
		"two config zero":    {TwoConfig{}, `{}`},
		"two config both":    {TwoConfig{CircleConfig: &CircleConfig{}, Variant1: &TwoConfig1{}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := json.Marshal(tc.in)
			if tc.want == "" {
				if err == nil {
					t.Fatalf("encoded two variants as %s", got)
				}
				return
			}
			if err != nil || normalize(t, got) != tc.want {
				t.Fatalf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestUnionUnmarshal(t *testing.T) {
	const transcribe = `{"config":{"language":"en"},"createdAt":"2027-01-01T00:00:00Z","description":"","enabled":true,"id":"tr_1","kind":"transcribe","name":"n","prefix":"live/","revision":"7","trigger":"on_subscribe","updatedAt":"2027-01-01T00:00:00Z"}`
	// Start from another variant, which decoding must replace.
	known := roundTrip(t, transcribe, Transform{Unknown: json.RawMessage(`{}`)})
	if known.Kind != "transcribe" || known.Unknown != nil || known.Transcribe == nil || known.Transcribe.Revision != "7" || *known.Transcribe.Config.Language != "en" {
		t.Errorf("known kind = %+v", known)
	}
	const transcode = `{"extra":1,"id":"tr_2","kind":"transcode"}`
	unknown := roundTrip(t, transcode, Transform{Transcribe: &TransformTranscribe{}})
	if unknown.Kind != "transcode" || unknown.Transcribe != nil || string(unknown.Unknown) != transcode {
		t.Errorf("unknown kind = %+v", unknown)
	}
	if empty := roundTrip(t, `{}`, Transform{}); empty.Kind != "" || empty.Transcribe != nil {
		t.Errorf("empty = %+v", empty)
	}

	if one := roundTrip(t, `{"id":"1","kind":"circle"}`, One{}); one.Circle == nil || one.Circle.ID != "1" {
		t.Errorf("one = %+v", one)
	}
	if two := roundTrip(t, `{"kind":"square","side":3}`, Two{}); two.Square == nil || two.Square.Side != 3 || two.Circle != nil || two.Unknown != nil {
		t.Errorf("two = %+v", two)
	}
	if two := roundTrip(t, `{"kind":"hexagon"}`, Two{}); two.Kind != "hexagon" || two.Square != nil || two.Circle != nil || two.Unknown == nil {
		t.Errorf("two unknown = %+v", two)
	}
	if in := roundTrip(t, `{"kind":"rounded-square","side":3}`, TwoInput{}); in.RoundedSquare == nil || in.RoundedSquare.Side != 3 {
		t.Errorf("closed = %+v", in)
	}

	for _, tc := range []struct {
		data string
		out  any
	}{
		{`{"kind":"hexagon"}`, new(TwoInput)}, // a closed union has no catch-all
		{`{}`, new(TwoInput)},
		{`{"kind":1}`, new(Transform)},
		{`[]`, new(Transform)},
		{`{"kind":"transcribe","enabled":"yes"}`, new(Transform)},
	} {
		if err := json.Unmarshal([]byte(tc.data), tc.out); err == nil {
			t.Errorf("%s decoded into %+v", tc.data, tc.out)
		}
	}
}

// An ambiguous failure of a transform update is retried with the same body.
func TestUpdateTransformRetries(t *testing.T) {
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		bodies = append(bodies, r.Method+" "+r.URL.Path+" "+string(body))
		if len(bodies) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"id":"tr_1","kind":"transcribe","revision":"2"}`))
	}))
	defer server.Close()
	c, err := New(server.URL+"/v1", "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	var out Transform
	if err := c.UpdateTransform(t.Context(), "p", "tr_1", TransformPatch{Revision: "1"}, &out); err != nil {
		t.Fatal(err)
	}
	want := `PATCH /v1/projects/p/transforms/tr_1 {"revision":"1"}`
	if strings.Join(bodies, "\n") != want+"\n"+want {
		t.Errorf("requests = %q", bodies)
	}
	if out.Transcribe == nil || out.Transcribe.Revision != "2" {
		t.Errorf("response = %+v", out)
	}
}

// roundTrip decodes data over v and checks that v encodes back to data.
func roundTrip[T any](t *testing.T, data string, v T) T {
	t.Helper()
	if err := json.Unmarshal([]byte(data), &v); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(v)
	if err != nil || normalize(t, out) != data {
		t.Errorf("round trip of %s = %s, %v", data, out, err)
	}
	return v
}

// normalize sorts an object's members.
func normalize(t *testing.T, data []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
