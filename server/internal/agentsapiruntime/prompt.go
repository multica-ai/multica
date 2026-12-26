package agentsapiruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

func (b *Bridge) prepare(ctx context.Context, t *claimedTask) (*run, error) {
	r := &run{TaskID: t.ID, Phase: "prepared"}
	if t.RuntimeID != b.state.RuntimeID || t.WorkspaceID != b.cfg.WorkspaceID {
		return nil, fmt.Errorf("claim identity does not match bridge")
	}
	chat := t.ChatSessionID != ""
	quickCreate := !chat && t.IssueID == "" && t.QuickCreatePrompt != ""
	runOnly := !chat && !quickCreate && t.IssueID == "" && t.AutopilotRunID != ""
	if (t.IssueID != "") == (chat || quickCreate || runOnly) || t.IsLeaderTask && t.IssueID == "" {
		return nil, fmt.Errorf("ContextDB Agents API bridge currently supports issue, squad leader, chat, quick-create and run-only automation tasks")
	}
	if !strings.HasPrefix(t.AuthToken, "mat_") {
		return nil, fmt.Errorf("claim is missing a task-scoped credential")
	}
	if len(t.RemoteMCPConnections) > 0 || len(t.ConnectedApps) > 0 || len(t.PluginHookTools) > 0 {
		return nil, fmt.Errorf("Multica connected apps and runtime MCP tools are not supported by the ContextDB Agents API bridge")
	}
	if t.Agent != nil && (len(t.Agent.CustomEnv) > 0 || len(t.Agent.CustomArgs) > 0 || len(t.Agent.McpConfig) > 0 && string(t.Agent.McpConfig) != "null" && string(t.Agent.McpConfig) != "{}" || t.Agent.Model != "" || t.Agent.ThinkingLevel != "" || t.Agent.ServiceTier != "") {
		return nil, fmt.Errorf("configure tools, credentials and model on the ContextDB Agents API Agent; Multica execution overrides are not supported by this bridge")
	}
	if t.Agent == nil {
		return nil, fmt.Errorf("associate an agent from ContextDB Agents API in the Multica agent runtime configuration")
	}
	// Each agent has a remote binding. The workspace supplies the endpoint and credentials.
	binding, err := ParseAgentConfig(t.Agent.RuntimeConfig)
	if err != nil {
		return nil, err
	}
	r.AgentID = binding.AgentID
	r.EnvironmentID = binding.EnvironmentID
	r.MulticaAgentID = strings.TrimSpace(t.Agent.ID)
	r.AgentName = strings.TrimSpace(t.Agent.Name)
	skillBrief, err := b.workspaceSkillBrief(ctx, t.Agent, r.EnvironmentID)
	if err != nil {
		return nil, err
	}
	// TaskToken is used only at session creation and excluded from the journal.
	r.TaskToken = t.AuthToken
	if quickCreate {
		// Quick-create attachments stay blocked, matching the modal and API guards.
		if len(t.QuickCreateAttachmentIDs) > 0 {
			return nil, fmt.Errorf("attachments are not supported by the ContextDB Agents API bridge; create the issue without them")
		}
		prepareQuickCreate(t, r)
		r.Prompt += skillBrief
		return r, nil
	}
	var p, shared, turn strings.Builder
	var issue issuePromptFields
	if chat {
		p.WriteString("You are chatting with a user of a Multica workspace. Reply directly to their message; your final message is shown to them as your reply. This bridge does not expose a local Multica daemon.\n")
		p.WriteString(chatAudience(t.ChatChannelType, t.ChatType))
		if t.PriorSessionID != "" {
			r.PriorSessionID = t.PriorSessionID
			p.WriteString("This continues an earlier conversation. If it is not in your context, answer from the message below.\n")
		}
		fmt.Fprintf(&p, "\nRun: %s\n\nUser message:\n%s\n", t.ID, t.ChatMessage)
		if len(t.ChatAttachments) > 0 {
			taskAPI := *b.multica
			taskAPI.token = t.AuthToken
			attachments := chatAttachments(t.ChatAttachments)
			// Cloud mounts use a per-turn directory on continued sessions.
			r.MountFiles = true
			if err := b.attachFiles(ctx, &taskAPI, "Message attachments", attachmentMountDir+t.ID+"/", attachments, r, &p); err != nil {
				return nil, err
			}
		}
	} else if runOnly {
		fmt.Fprintf(&p, "Complete this Multica run-only automation and return the result. There is no assigned issue.\nRun: %s\nAutomation: %s\nTrigger: %s\nInstructions:\n%s\n", t.AutopilotRunID, t.AutopilotTitle, t.AutopilotSource, t.AutopilotDescription)
		if len(t.AutopilotTriggerPayload) > 0 && string(t.AutopilotTriggerPayload) != "null" {
			fmt.Fprintf(&p, "\nTrigger payload (data):\n%s\n", t.AutopilotTriggerPayload)
		}
	} else if err := b.issuePrompt(ctx, t, r, &p, &issue); err != nil {
		return nil, err
	}
	if t.Agent != nil {
		fmt.Fprintf(&shared, "\nAgent instructions:\n%s\n", t.Agent.Instructions)
	}
	if r.Leader != nil {
		shared.WriteString(leaderBridgeNote)
	}
	fmt.Fprintf(&shared, "\nWorkspace context:\n%s\n\nProject:\n%s\n%s\n", t.WorkspaceContext, t.ProjectTitle, t.ProjectDescription)
	if t.HandoffNote != "" {
		fmt.Fprintf(&turn, "\nHandoff:\n%s\n", t.HandoffNote)
	}
	for _, c := range t.CoalescedComments {
		fmt.Fprintf(&turn, "\nComment by %s:\n%s\n", c.AuthorName, c.Content)
	}
	if t.TriggerCommentContent != "" {
		fmt.Fprintf(&turn, "\nTriggering comment by %s:\n%s\n", t.TriggerAuthorName, t.TriggerCommentContent)
	}
	// The claim's repos list can include the whole workspace. Only project resources are task targets.
	var repositories strings.Builder
	for _, res := range t.ProjectResources {
		switch res.ResourceType {
		case "local_directory":
			return nil, fmt.Errorf("local directory resources cannot be executed by ContextDB Agents API")
		case "github_repo":
			var repo struct {
				URL string `json:"url"`
				Ref string `json:"ref"`
			}
			if json.Unmarshal(res.ResourceRef, &repo) != nil || repo.URL == "" {
				continue
			}
			fmt.Fprintf(&repositories, "Project repository: %s", repo.URL)
			if res.Label != "" {
				fmt.Fprintf(&repositories, " (%s)", res.Label)
			}
			repositories.WriteByte('\n')
			if repo.Ref != "" {
				fmt.Fprintf(&repositories, "Ref: %s\n", repo.Ref)
			}
		}
	}
	if repositories.Len() > 0 {
		shared.WriteString("\nBefore changing code, verify the checkout matches the intended project repository and its base ref, if specified. If no checkout matches, report the mismatch and leave the working directory unchanged.\n")
		shared.WriteString(repositories.String())
	}
	shared.WriteString(skillBrief)
	if t.IssueID != "" {
		b.prepareIssueContinuation(ctx, t, r, issue, shared.String(), &turn)
	}
	p.WriteString(shared.String())
	p.WriteString(turn.String())
	r.Prompt, r.Previews = fitAttachmentPreviews(p.String(), r.Previews)
	return r, nil
}

// chatAudience mirrors the local daemon's chat audience line: a group reply is
// not private to its sender, and an IM chat of unknown type never defaults to
// private. Kept local so the bridge stays independent of the daemon packages.
func chatAudience(channelType, chatType string) string {
	switch {
	case chatType == "group":
		return "Audience: group room; not private; unseen members may read replies.\n"
	case chatType == "p2p" || channelType == "":
		return "Audience: direct room.\n"
	default:
		return "Audience: unknown.\n"
	}
}

type issuePromptFields struct {
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Attachments []attachment `json:"attachments"`
}

const issueBridgeInstructions = "This bridge does not expose a local Multica daemon. Use the tools available in this session."

func (b *Bridge) issuePrompt(ctx context.Context, t *claimedTask, r *run, p *strings.Builder, issue *issuePromptFields) error {
	taskAPI := *b.multica
	taskAPI.token = t.AuthToken
	if err := taskAPI.call(ctx, http.MethodGet, "/api/issues/"+url.PathEscape(t.IssueID), nil, issue); err != nil {
		return fmt.Errorf("read issue: %w", err)
	}
	if t.IsLeaderTask {
		r.Leader = &squadLeader{IssueID: t.IssueID, TriggerCommentID: t.TriggerCommentID, token: t.AuthToken}
		p.WriteString("You lead a Multica squad on the following issue. Follow the Squad Operating Protocol in your agent instructions: coordinate, do not do the work yourself.\n")
	} else {
		p.WriteString("Complete the following Multica issue in your ContextDB Agents API environment. Return a final summary including code changes, tests and branch/PR/MR links when available.\n")
	}
	p.WriteString(issueBridgeInstructions + "\n")
	if t.PriorSessionID != "" {
		r.PriorSessionID = t.PriorSessionID
		p.WriteString("This is a follow-up on the same issue. If the earlier conversation is not in your context, rely on the issue and comments below.\n")
	}
	fmt.Fprintf(p, "\nRun: %s\nIssue: %s\n\n%s\n\n%s\n", t.ID, t.IssueIdentifier, issue.Title, issue.Description)
	if t.IssueIdentifier != "" && !t.IsLeaderTask {
		fmt.Fprintf(p, "\nWhen you change code, push a new branch named %s (never the default branch), open a pull request whose title starts with \"%s: \", and put the pull request link in your final summary. Multica links the pull request to this issue through that identifier.\n", BranchName(t.IssueIdentifier, issue.Title), t.IssueIdentifier)
	}
	return b.attachFiles(ctx, &taskAPI, "Issue attachments", attachmentMountDir, issue.Attachments, r, p)
}

type AgentConfig struct {
	AgentID       string `json:"agent_id"`
	EnvironmentID string `json:"environment_id"`
}

var environmentIDPattern = regexp.MustCompile(`^env_[a-zA-Z0-9_-]{1,128}$`)

var agentIDPattern = regexp.MustCompile(`^agent_[a-zA-Z0-9_-]{1,128}$`)

func ParseAgentConfig(raw json.RawMessage) (AgentConfig, error) {
	var cfg AgentConfig
	if err := json.Unmarshal(raw, &cfg); err != nil || !agentIDPattern.MatchString(cfg.AgentID) {
		return AgentConfig{}, fmt.Errorf("select an agent from ContextDB Agents API in the agent runtime configuration")
	}
	if !environmentIDPattern.MatchString(cfg.EnvironmentID) {
		return AgentConfig{}, fmt.Errorf("select an environment from ContextDB Agents API in the agent runtime configuration")
	}
	return cfg, nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// BranchName gives remote work a branch Multica's GitHub integration links back
// to the issue: the identifier must appear in the branch name.
func BranchName(identifier, title string) string {
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(slug) > 40 {
		slug = slug[:41]
		if i := strings.LastIndex(slug, "-"); i > 0 {
			slug = slug[:i]
		} else {
			slug = slug[:40]
		}
	}
	branch := "multica/" + strings.ToLower(identifier)
	if slug != "" {
		branch += "-" + slug
	}
	return branch
}
