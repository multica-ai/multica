package httptransport

import (
	"net/http"
	"time"
)

func CloneDefault() http.RoundTripper {
	if transport, ok := http.DefaultTransport.(*http.Transport); ok {
		cloned := transport.Clone()
		// Always resolve proxies through Proxy so CLI/daemon clients honor
		// the OS system proxy, not only environment variables.
		cloned.Proxy = Proxy
		if cloned.HTTP2 == nil {
			cloned.HTTP2 = &http.HTTP2Config{}
		}
		cloned.HTTP2.SendPingTimeout = 15 * time.Second
		cloned.HTTP2.PingTimeout = 10 * time.Second
		return cloned
	}
	return http.DefaultTransport
}

// HTTP1Only returns a copy of base that never negotiates HTTP/2. It is for
// uploads to servers that keep the default 64 KiB HTTP/2 stream window: one
// upload then moves at most 64 KiB per round trip, however fast the link is.
func HTTP1Only(base *http.Transport) *http.Transport {
	tr := base.Clone()
	if tr.TLSClientConfig != nil {
		tr.TLSClientConfig.NextProtos = nil // else ALPN can still select h2
	}
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP1(true)
	return tr
}
