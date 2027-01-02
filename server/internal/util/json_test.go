package util

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeJSONKeepIntegers(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"64-bit integers", `[-9223372036854775808,18446744073709551615]`, `[-9223372036854775808,18446744073709551615]`},
		{"128-bit integers", `[-170141183460469231731687303715884105728,340282366920938463463374607431768211455]`, `[-1.7014118346046923e+38,3.402823669209385e+38]`},
		{"nested integer", `{"a":[{"id":1234567890123456789}]}`, `{"a":[{"id":1234567890123456789}]}`},
		{"decimals", `[12.50,1e-200000]`, `[12.5,0]`},
		{"large exponent", `1e300`, `1e+300`},
		{"1e300 returned by JSONB", "1" + strings.Repeat("0", 300), `1e+300`},
		{"1e39 returned by JSONB", "1" + strings.Repeat("0", 39), `1e+39`},
		{"integer that rounds to 1e21", `999999999999999999999`, `1e+21`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := DecodeJSONKeepIntegers([]byte(tc.in))
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			got, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestDecodeJSONKeepIntegers_RejectsWhatUnmarshalRejects(t *testing.T) {
	for _, in := range []string{`1e400`, `{"a":[1e400]}`, `{"a":1} x`, `{"a":1}{"b":2}`, `{"a":`, ``} {
		if v, err := DecodeJSONKeepIntegers([]byte(in)); err == nil {
			t.Errorf("%q decoded to %v, want an error", in, v)
		}
	}
}
