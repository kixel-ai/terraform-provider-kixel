package provider

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestSameInstant(t *testing.T) {
	const utc = "2030-01-01T00:00:00Z"
	for _, tc := range []struct {
		a, b types.String
		want bool
	}{
		{types.StringValue(utc), types.StringValue("2030-01-01T00:00:00+00:00"), true},
		{types.StringValue(utc), types.StringValue("2029-12-31T19:00:00.000-05:00"), true},
		{types.StringValue(utc), types.StringValue("2030-01-01T00:00:00.000001Z"), false},
		{types.StringValue(utc), types.StringValue("2030-01-01T00:00:00+01:00"), false},
		{types.StringValue(utc), types.StringNull(), false},
		{types.StringValue(utc), types.StringUnknown(), false},
		{types.StringNull(), types.StringNull(), false},
		{types.StringValue("soon"), types.StringValue("soon"), false},
	} {
		if sameInstant(tc.a, tc.b) != tc.want || sameInstant(tc.b, tc.a) != tc.want {
			t.Errorf("sameInstant(%s, %s): want %t", tc.a, tc.b, tc.want)
		}
	}
}

// Any two offsets spell one instant equally, and one microsecond separates two.
func TestSameInstantProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for range 10_000 {
		at := time.UnixMicro(rng.Int64N(4e15))
		spell := func(at time.Time) types.String {
			zone := time.FixedZone("", 60*(rng.IntN(2*14*60+1)-14*60))
			layout := []string{time.RFC3339Nano, "2006-01-02T15:04:05.000000Z07:00", "2006-01-02T15:04:05.000000-07:00"}[rng.IntN(3)]
			return types.StringValue(at.In(zone).Format(layout))
		}
		a, b, next := spell(at), spell(at), spell(at.Add(time.Microsecond))
		if !sameInstant(a, b) || sameInstant(a, next) {
			t.Fatalf("a = %s, b = %s, next = %s", a, b, next)
		}
	}
}

func FuzzParseRFC3339(f *testing.F) {
	for _, seed := range []string{"2030-01-01T00:00:00Z", "2030-01-01T00:00:00.123456+01:30", "2030-01-01T00:00:00.1234567Z", "2030-01-01", "0000-01-01T00:00:00+23:59", ""} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		at, err := parseRFC3339(s)
		if err != nil {
			return
		}
		// The API's microsecond storage must preserve every accepted value.
		if !time.UnixMicro(at.UnixMicro()).Equal(at) {
			t.Fatalf("%q loses precision", s)
		}
	})
}
