package auth

import (
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// LocalLoginCodeConfig requires an operator to restrict ingress to a trusted
// local machine. Local URLs and browser headers do not prove network isolation:
// a reverse proxy or tunnel can hide a remote caller behind a local connection.
type LocalLoginCodeConfig struct {
	Enabled        bool
	OfficialCloud  bool
	LogDelivery    bool
	AppURL         string
	FrontendOrigin string
	PublicURL      string
}

// AllowsRequest limits code disclosure to the configured local browser flow.
// It deliberately does not infer trust from Host, forwarded headers, private
// addresses, or APP_ENV; production-mode local installations keep their guards.
func (c LocalLoginCodeConfig) AllowsRequest(r *http.Request) bool {
	if !c.Enabled || c.OfficialCloud || !c.LogDelivery || r.Method != http.MethodPost {
		return false
	}

	appOrigin, ok := localLoginOrigin(c.AppURL)
	if !ok {
		return false
	}
	for _, configuredURL := range []string{c.FrontendOrigin, c.PublicURL} {
		if strings.TrimSpace(configuredURL) != "" {
			if _, ok := localLoginOrigin(configuredURL); !ok {
				return false
			}
		}
	}

	if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != appOrigin {
		return false
	}
	if len(r.Header.Values("Content-Type")) != 1 {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return false
	}

	// Fetch metadata is absent in some clients. When supplied, only a normal
	// same-origin/site fetch is eligible; navigation and cross-site requests are not.
	for name, allowed := range map[string][]string{
		"Sec-Fetch-Site": {"same-origin", "same-site"},
		"Sec-Fetch-Mode": {"cors", "same-origin"},
		"Sec-Fetch-Dest": {"empty"},
	} {
		values := r.Header.Values(name)
		if len(values) > 1 {
			return false
		}
		if len(values) == 0 {
			continue
		}
		match := false
		for _, value := range allowed {
			if values[0] == value {
				match = true
				break
			}
		}
		if !match {
			return false
		}
	}
	return len(r.Header.Values("Sec-Fetch-User")) == 0
}

func localLoginOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Opaque != "" ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host != "localhost" {
		address, err := netip.ParseAddr(host)
		if err != nil || !address.Unmap().IsLoopback() || address.Zone() != "" {
			return "", false
		}
		host = address.String()
	}
	port := u.Port()
	if strings.HasSuffix(u.Host, ":") {
		return "", false
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", false
		}
		if (scheme == "http" && n == 80) || (scheme == "https" && n == 443) {
			port = ""
		} else {
			port = strconv.Itoa(n)
		}
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host, true
}
