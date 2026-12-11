package daemon

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// Claude transcripts can survive or be copied after their recorded workdir
// has gone. Inspect the latest recorded cwd before passing --resume; unlike the
// transcript's project directory, it can name an older, removed worktree.
func claudeSessionCwdPresent(task *Task, workDir string) bool {
	var customEnv map[string]string
	if task.Agent != nil {
		customEnv = sanitizeAgentEnv(task.Agent.CustomEnv)
	}
	var cwd string
	configDir, err := agent.ClaudeConfigDir(customEnv, workDir)
	if err == nil {
		if path := claudeResumeTranscriptPath(configDir, workDir, task.PriorSessionID); path != "" {
			cwd = lastClaudeRecordedCwd(path)
		}
	}
	if cwd == "" {
		cwd = task.PriorWorkDir
	}
	if cwd == "" {
		return true
	}
	if !filepath.IsAbs(cwd) {
		cwd = filepath.Join(workDir, cwd)
	}
	info, err := os.Stat(cwd)
	return err == nil && info.IsDir()
}

// Prefer the transcript in the launch cwd's project; Claude can also discover
// sessions in another project directory, so fall back to the newest copy.
func claudeResumeTranscriptPath(configDir, workDir, sessionID string) string {
	if sessionID == "" || sessionID == "." || sessionID == ".." || strings.ContainsAny(sessionID, "/\\:\x00") {
		return ""
	}
	projectsDir := filepath.Join(configDir, "projects")
	local := filepath.Join(projectsDir, encodeTranscriptCwd(workDir), sessionID+".jsonl")
	if info, err := os.Stat(local); err == nil && info.Mode().IsRegular() {
		return local
	}
	projects, err := os.ReadDir(projectsDir)
	if err != nil {
		return ""
	}
	var newest string
	var newestInfo os.FileInfo
	for _, project := range projects {
		path := filepath.Join(projectsDir, project.Name(), sessionID+".jsonl")
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && (newestInfo == nil || info.ModTime().After(newestInfo.ModTime())) {
			newest, newestInfo = path, info
		}
	}
	return newest
}

// Claude writes cwd on conversation records, not on every JSONL entry. An
// unreadable transcript or one without a cwd is not evidence of a stale cwd.
func lastClaudeRecordedCwd(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	var cwd string
	for {
		line, readErr := reader.ReadBytes('\n')
		var record struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(line, &record) == nil && record.Cwd != "" {
			cwd = record.Cwd
		}
		if readErr == io.EOF {
			return cwd
		}
		if readErr != nil {
			return ""
		}
	}
}
