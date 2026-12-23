package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// This filename is shared with the daemon's short-lived credential handoff.
const residentTaskContextFile = ".multica_resident_task.json"

type residentTaskCredential struct {
	TaskID      string `json:"task_id"`
	AgentID     string `json:"agent_id"`
	WorkspaceID string `json:"workspace_id"`
	Token       string `json:"token"`
}

// residentOwnerMode reports a process under a resident Hermes gateway. Its
// tools run as the runtime owner's OS user, so a member token found in the
// environment or CLI config belongs to the owner, never to the running agent.
func residentOwnerMode() bool {
	return os.Getenv("MULTICA_RESIDENT_OWNER") == "1"
}

func residentOwnerHint() string {
	return "; MULTICA_RESIDENT_OWNER=1 is set, so this command runs under a resident gateway and needs the task handoff file " + residentTaskContextFile + " in the run's directory tree. Run it from the task's working directory instead of falling back to the owner's member token"
}

// Resident tools inherit the owner's environment, so discover task identity from their workdir.
func residentTaskCredentialFromCwd(token string) *residentTaskCredential {
	if !residentOwnerMode() || os.Getenv("MULTICA_TASK_ID") != "" || strings.HasPrefix(token, "mat_") {
		return nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return nil
	}
	for {
		data, err := os.ReadFile(filepath.Join(dir, residentTaskContextFile))
		if err == nil {
			var credential residentTaskCredential
			if json.Unmarshal(data, &credential) == nil && credential.TaskID != "" && strings.HasPrefix(credential.Token, "mat_") {
				return &credential
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}
