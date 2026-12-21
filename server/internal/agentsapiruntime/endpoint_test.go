package agentsapiruntime

import (
	"context"
	"testing"
)

func TestManagedAgentsAPIEndpoint(t *testing.T) {
	for _, raw := range []string{
		"https://api.example.test/",
		"https://api.example.test/v1/agents-api/",
		"https://api.example.test/v1/agents-api/api/v1/cloud/",
	} {
		got, err := ManagedBaseURL(raw)
		if err != nil || got != "https://api.example.test/v1/agents-api" {
			t.Fatalf("normalize %q: %q, %v", raw, got, err)
		}
	}
	got, err := ManagedBaseURL("https://api.example.test/api/v1/cloud/")
	if err != nil || got != "https://api.example.test/api/v1/cloud" {
		t.Fatalf("legacy native endpoint: %q, %v", got, err)
	}
	const gateway = "https://context-database.aliyuncs.com"
	for _, raw := range []string{gateway, gateway + "/", gateway + "/v1/agents-api/"} {
		got, err := ManagedBaseURL(raw)
		if err != nil || got != gateway+"/v1/agents-api" || managedAPIBase(got) != got {
			t.Fatalf("normalize gateway %q: %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"http://api.example.test", "https://user@api.example.test", "https://api.example.test?token=secret"} {
		if _, err := ManagedBaseURL(raw); err == nil {
			t.Errorf("accepted unsafe URL %q", raw)
		}
	}
	for _, raw := range []string{"https://127.0.0.1", "https://10.0.0.1", "https://169.254.169.254"} {
		if _, err := ManagedHTTPClient(context.Background(), raw); err == nil {
			t.Errorf("accepted private endpoint %q", raw)
		}
	}
}
