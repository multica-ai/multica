package qoderruntime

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
	r := &run{TaskID: t.ID, Phase: "prepared", Resources: []map[string]any{}}
	if t.RuntimeID != b.state.RuntimeID || t.WorkspaceID != b.cfg.WorkspaceID {
		return nil, fmt.Errorf("claim identity does not match bridge")
	}
	chat := t.ChatSessionID != ""
	quickCreate := !chat && t.IssueID == "" && t.QuickCreatePrompt != ""
	if (t.IssueID != "") == (chat || quickCreate) || t.IsLeaderTask && t.IssueID == "" {
		return nil, fmt.Errorf("Qoder bridge currently supports issue, squad leader, chat and quick-create runs only")
	}
	if !strings.HasPrefix(t.AuthToken, "mat_") {
		return nil, fmt.Errorf("claim is missing a task-scoped credential")
	}
	if len(t.RemoteMCPConnections) > 0 || len(t.ConnectedApps) > 0 || len(t.PluginHookTools) > 0 {
		return nil, fmt.Errorf("Multica connected apps and runtime MCP tools are not supported by the Qoder bridge")
	}
	if t.Agent == nil {
		return nil, fmt.Errorf("associate an agent from Qoder Cloud Agents in the Multica agent runtime configuration")
	}
	if field := executionOverrideField(t.Agent); field != "" {
		return nil, fmt.Errorf("configure skills, tools, credentials and model on the Qoder Agent; Multica execution overrides are not supported by this bridge: %s", field)
	}
	binding, err := ParseAgentConfig(t.Agent.RuntimeConfig)
	if err != nil {
		return nil, err
	}
	r.AgentID = binding.AgentID
	if quickCreate {
		// Quick-create attachments stay blocked, matching the modal and API guards.
		if len(t.QuickCreateAttachmentIDs) > 0 {
			return nil, fmt.Errorf("attachments are not supported by the Qoder bridge; create the issue without them")
		}
		return prepareQuickCreate(t, r), nil
	}
	var p strings.Builder
	if chat {
		p.WriteString("You are chatting with a user of a Multica workspace. Reply directly to their message; your final message is shown to them as your reply. This bridge does not expose a local Multica daemon.\n")
		p.WriteString(chatAudience(t.ChatChannelType, t.ChatType))
		r.Reply = &replyFiles{Locale: t.ChatNoticeLocale, token: t.AuthToken}
		fmt.Fprintf(&p, "Multica attempts to attach files you deliver with DeliverArtifacts to your reply and adds a delivery notice if a transfer fails or cannot be confirmed. A file over %d MB is not attached; tell the user so instead of saying it was sent.\n", maxReplyFileBytes>>20)
		if t.PriorSessionID != "" {
			r.PriorSessionID = t.PriorSessionID
			p.WriteString("This continues an earlier conversation. If it is not in your context, answer from the message below.\n")
		}
		fmt.Fprintf(&p, "\nRun: %s\n\nUser message:\n%s\n", t.ID, t.ChatMessage)
		if len(t.ChatAttachments) > 0 {
			taskAPI := *b.multica
			taskAPI.token = t.AuthToken
			attachments := chatAttachments(t.ChatAttachments)
			// Each message mounts under its own run, so files with the same
			// name from earlier turns of a continued session stay intact.
			r.MountFiles = true
			if err := b.attachFiles(ctx, &taskAPI, "Message attachments", attachmentMountDir+t.ID+"/", attachments, r, &p); err != nil {
				return nil, err
			}
		}
	} else if err := b.issuePrompt(ctx, t, r, &p); err != nil {
		return nil, err
	}
	if t.Agent != nil {
		fmt.Fprintf(&p, "\nAgent instructions:\n%s\n", t.Agent.Instructions)
	}
	if r.Leader != nil {
		p.WriteString(leaderBridgeNote)
	}
	fmt.Fprintf(&p, "\nWorkspace context:\n%s\n\nProject:\n%s\n%s\n", t.WorkspaceContext, t.ProjectTitle, t.ProjectDescription)
	if t.HandoffNote != "" {
		fmt.Fprintf(&p, "\nHandoff:\n%s\n", t.HandoffNote)
	}
	for _, c := range t.CoalescedComments {
		fmt.Fprintf(&p, "\nComment by %s:\n%s\n", c.AuthorName, c.Content)
	}
	if t.TriggerCommentContent != "" {
		fmt.Fprintf(&p, "\nTriggering comment by %s:\n%s\n", t.TriggerAuthorName, t.TriggerCommentContent)
	}
	for _, res := range t.ProjectResources {
		if res.ResourceType == "local_directory" {
			return nil, fmt.Errorf("local directory resources cannot be executed by Qoder Cloud Agents")
		}
		if res.ResourceType != "github_repo" {
			continue
		}
		var ref Repository
		if err := json.Unmarshal(res.ResourceRef, &ref); err != nil {
			return nil, fmt.Errorf("invalid repository resource")
		}
		resource, err := repositoryResource(ref)
		if err != nil {
			return nil, err
		}
		r.Resources = append(r.Resources, resource)
		if len(r.Resources) > 1 {
			return nil, fmt.Errorf("Qoder Cloud Agents supports one project repository per run")
		}
	}
	// Project repositories win; otherwise use the agent's default repository,
	// and finally the workspace's only repository when it has a credential.
	if len(r.Resources) == 0 && binding.Repository != nil && binding.Repository.URL != "" {
		resource, err := repositoryResource(*binding.Repository)
		if err != nil {
			return nil, err
		}
		r.Resources = append(r.Resources, resource)
	}
	if len(r.Resources) == 0 && len(t.Repos) == 1 {
		if resource, err := repositoryResource(Repository{URL: t.Repos[0].URL}); err == nil {
			if _, _, _, err := b.sessionResources(ctx, []map[string]any{resource}); err == nil {
				r.Resources = append(r.Resources, resource)
			}
		}
	}
	for _, repo := range t.Repos {
		fmt.Fprintf(&p, "\nAvailable repository: %s (%s)\n", repo.URL, repo.Description)
	}
	r.Prompt = p.String()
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

func (b *Bridge) issuePrompt(ctx context.Context, t *claimedTask, r *run, p *strings.Builder) error {
	taskAPI := *b.multica
	taskAPI.token = t.AuthToken
	var issue struct {
		Title       string       `json:"title"`
		Description string       `json:"description"`
		Attachments []attachment `json:"attachments"`
	}
	if err := taskAPI.call(ctx, http.MethodGet, "/api/issues/"+url.PathEscape(t.IssueID), nil, &issue); err != nil {
		return fmt.Errorf("read issue: %w", err)
	}
	if t.IsLeaderTask {
		r.Leader = &squadLeader{IssueID: t.IssueID, TriggerCommentID: t.TriggerCommentID, token: t.AuthToken}
		p.WriteString("You lead a Multica squad on the following issue. Follow the Squad Operating Protocol in your agent instructions: coordinate, do not do the work yourself. This bridge does not expose a local Multica daemon.\n")
	} else {
		p.WriteString("Complete the following Multica issue in your Qoder environment. Return a final summary including code changes, tests and branch/PR/MR links when available. This bridge does not expose a local Multica daemon.\n")
	}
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

// Repository is a GitHub repository and optional branch mounted into a session.
type Repository struct {
	URL string `json:"url"`
	Ref string `json:"ref,omitempty"`
}

// AgentConfig is the runtime_config of a Multica agent bound to Qoder.
type AgentConfig struct {
	AgentID    string      `json:"qoder_agent_id"`
	Repository *Repository `json:"repository,omitempty"`
}

// ParseAgentConfig validates the Qoder binding stored on a Multica agent.
func ParseAgentConfig(raw json.RawMessage) (AgentConfig, error) {
	var cfg AgentConfig
	if err := json.Unmarshal(raw, &cfg); err != nil || !ValidAgentID(cfg.AgentID) {
		return cfg, fmt.Errorf("associate an agent from Qoder Cloud Agents in the Multica agent runtime configuration")
	}
	if cfg.Repository != nil && cfg.Repository.URL != "" {
		if _, err := repositoryResource(*cfg.Repository); err != nil {
			return cfg, fmt.Errorf("default repository: %w", err)
		}
	}
	return cfg, nil
}

var commitRef = regexp.MustCompile(`^[a-fA-F0-9]{40}([a-fA-F0-9]{24})?$`)

func repositoryResource(ref Repository) (map[string]any, error) {
	u, err := url.Parse(ref.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("repositories must use an HTTPS github.com URL without credentials")
	}
	resource := map[string]any{"type": "github_repository", "url": ref.URL}
	if strings.HasPrefix(ref.Ref, "refs/tags/") || commitRef.MatchString(ref.Ref) {
		return nil, fmt.Errorf("Qoder Cloud Agents supports branch refs only")
	}
	if name := strings.TrimPrefix(ref.Ref, "refs/heads/"); name != "" {
		resource["checkout"] = map[string]string{"type": "branch", "name": name}
	}
	return resource, nil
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

// Only return static field names: the failure is persisted and shown to users.
func executionOverrideField(a *claimedAgent) string {
	switch {
	case hasCustomSkills(a.Skills):
		return "skills"
	case hasCustomSkillRefs(a.SkillRefs):
		return "skill_refs"
	case len(a.CustomEnv) > 0:
		return "custom_env"
	case len(a.CustomArgs) > 0:
		return "custom_args"
	case len(a.McpConfig) > 0 && string(a.McpConfig) != "null" && string(a.McpConfig) != "{}":
		return "mcp_config"
	case a.Model != "":
		return "model"
	case a.ThinkingLevel != "":
		return "thinking_level"
	case a.ServiceTier != "":
		return "service_tier"
	}
	return ""
}

// Inline built-in skills have no ID and assume local CLI tools. Do not inject
// those tools into a managed Qoder session; custom skills must be configured there.
func hasCustomSkills(skills []claimedSkill) bool {
	for _, s := range skills {
		if s.ID != "" {
			return true
		}
	}
	return false
}

// Bundle refs carry an ID even for built-ins. Ignore only identities matching
// service.BuiltinSkillID, without resolving or staging any bundles.
func hasCustomSkillRefs(refs []json.RawMessage) bool {
	for _, raw := range refs {
		var ref struct {
			Source string `json:"source"`
			ID     string `json:"id"`
			Name   string `json:"name"`
		}
		if json.Unmarshal(raw, &ref) != nil || ref.Source != "builtin" ||
			ref.Name == "" || strings.TrimSpace(ref.Name) != ref.Name || ref.ID != "builtin:"+ref.Name {
			return true
		}
	}
	return false
}

// ValidAgentID validates the public Qoder Cloud Agents identifier without accepting URL fragments.
func ValidAgentID(id string) bool {
	return regexp.MustCompile(`^agent_[a-zA-Z0-9_-]{1,128}$`).MatchString(id)
}
