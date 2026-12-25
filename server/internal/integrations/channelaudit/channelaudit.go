// Package channelaudit builds the security audit events shared by the IM
// channel integrations: a workspace connecting a bot and a member binding
// their IM account (MUL-10297).
//
// Details carry platform names, row ids and a short hash of the external user
// id. They never carry bot tokens, app secrets or binding tokens.
package channelaudit

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/util"
)

// BotInstalled describes a bot connection. A valid installerID makes that
// member the actor; leave it zero to use the request principal.
type BotInstalled struct {
	WorkspaceID    pgtype.UUID
	InstallationID pgtype.UUID
	AgentID        pgtype.UUID
	Platform       string
	BotName        string
	InstallerID    pgtype.UUID
	Details        map[string]any
}

// BotInstalledEvent returns the integration.im_bot.installed event.
func BotInstalledEvent(b BotInstalled) securityaudit.Event {
	details := map[string]any{
		"platform":        b.Platform,
		"installation_id": util.UUIDToString(b.InstallationID),
		"agent_id":        util.UUIDToString(b.AgentID),
	}
	if b.BotName != "" {
		details["bot_name"] = b.BotName
	}
	for k, v := range b.Details {
		details[k] = v
	}
	label := b.BotName
	if label == "" {
		label = b.Platform
	}
	ev := securityaudit.Event{
		WorkspaceID: util.UUIDToString(b.WorkspaceID),
		Action:      securityaudit.ActionIMBotInstalled,
		TargetType:  "channel_installation",
		TargetID:    util.UUIDToString(b.InstallationID),
		TargetLabel: label,
		Details:     details,
	}
	if b.InstallerID.Valid {
		ev.ActorType = securityaudit.ActorMember
		ev.ActorID = util.UUIDToString(b.InstallerID)
	}
	return ev
}

// AccountBound describes a member binding their IM account. A valid UserID
// makes that member the actor; leave it zero to use the request principal.
type AccountBound struct {
	WorkspaceID    pgtype.UUID
	InstallationID pgtype.UUID
	Platform       string
	ExternalUserID string
	UserID         pgtype.UUID
	Details        map[string]any
}

// AccountBoundEvent returns the integration.im_account.bound event.
func AccountBoundEvent(b AccountBound) securityaudit.Event {
	details := map[string]any{
		"platform":              b.Platform,
		"installation_id":       util.UUIDToString(b.InstallationID),
		"external_user_id_hash": ExternalUserIDHash(b.ExternalUserID),
	}
	for k, v := range b.Details {
		details[k] = v
	}
	ev := securityaudit.Event{
		WorkspaceID: util.UUIDToString(b.WorkspaceID),
		Action:      securityaudit.ActionIMAccountBound,
		TargetType:  "channel_installation",
		TargetID:    util.UUIDToString(b.InstallationID),
		TargetLabel: b.Platform,
		Details:     details,
	}
	if b.UserID.Valid {
		ev.ActorType = securityaudit.ActorMember
		ev.ActorID = util.UUIDToString(b.UserID)
	}
	return ev
}

// ExternalUserIDHash is a short, stable fingerprint of an IM user id: enough
// to correlate rows for the same account without storing the id itself.
func ExternalUserIDHash(id string) string {
	if id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:8])
}
