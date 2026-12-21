package publicip

import (
	"net/netip"
	"testing"
)

func TestIsPublic(t *testing.T) {
	tests := []struct {
		address string
		want    bool
	}{
		{address: "8.8.8.8", want: true},
		{address: "2606:4700:4700::1111", want: true},
		{address: "64:ff9b::808:808", want: true},
		{address: "::ffff:8.8.8.8", want: true},
		{address: "2001:3::1", want: true},
		{address: "0.0.0.1"},
		{address: "10.0.0.1"},
		{address: "100.64.0.1"},
		{address: "127.0.0.1"},
		{address: "169.254.169.254"},
		{address: "192.0.0.1"},
		{address: "192.0.2.1"},
		{address: "192.88.99.1"},
		{address: "198.18.0.1"},
		{address: "198.51.100.1"},
		{address: "203.0.113.1"},
		{address: "224.0.0.1"},
		{address: "240.0.0.1"},
		{address: "::"},
		{address: "::1"},
		{address: "::192.0.2.1"},
		{address: "::ffff:10.0.0.1"},
		{address: "::ffff:8.8.8.8%eth0"},
		{address: "64:ff9b::7f00:1"},
		{address: "64:ff9b::169.254.169.254"},
		{address: "64:ff9b::192.0.2.1"},
		{address: "64:ff9b:1::7f00:1"},
		{address: "100::1"},
		{address: "100:0:0:1::1"},
		{address: "2001::ffff:7f00:1"},
		{address: "2001:2::1"},
		{address: "2001:10::1"},
		{address: "2001:20::1"},
		{address: "2001:db8::1"},
		{address: "2002:7f00:1::"},
		{address: "2606:4700:4700::1111%eth0"},
		{address: "3fff::1"},
		{address: "5f00::1"},
		{address: "fd00::1"},
		{address: "fe80::1"},
		{address: "fec0::1"},
		{address: "ff02::1"},
	}
	for _, tc := range tests {
		if got := isPublic(netip.MustParseAddr(tc.address)); got != tc.want {
			t.Errorf("isPublic(%s) = %v, want %v", tc.address, got, tc.want)
		}
	}
}
