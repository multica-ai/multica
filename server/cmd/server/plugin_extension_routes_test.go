package main

import (
	"io"
	"net/http"
	"testing"
)

func TestPluginExtensionRouteTrustBoundaries(t *testing.T) {
	paths := []string{
		"/data/test_case",
		"/data/test_case/11111111-2222-3333-4444-555555555555",
		"/tasks",
		"/agents",
		"/members",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, testServer.URL+"/v1"+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			_, _ = io.ReadAll(response.Body)
			if response.StatusCode != http.StatusUnauthorized {
				t.Fatalf("public API status = %d, want 401 without a plugin token", response.StatusCode)
			}

			req, err = http.NewRequest(http.MethodGet, testServer.URL+"/v1"+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer mpi_invalid")
			response, err = http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			_, _ = io.ReadAll(response.Body)
			if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusNotFound {
				t.Fatalf("public API status = %d, request did not reach the Action handler", response.StatusCode)
			}
		})
	}
}
