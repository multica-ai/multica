//go:build !personal

package handler

import "strings"

const qoderAPIURL = "https://api.qoder.com/api/v1/cloud"

var qoderAPIURLs = map[string]bool{qoderAPIURL: true, "https://api.qoder.com.cn/api/v1/cloud": true}

func qoderBaseURL(raw string) (string, bool) {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" {
		return qoderAPIURL, true
	}
	return base, qoderAPIURLs[base]
}
