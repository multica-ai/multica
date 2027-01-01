package protocol

// ValidIssueNotifyLevel accepts explicit overrides and the reset value.
func ValidIssueNotifyLevel(level string) bool {
	switch level {
	case "default", "all", "mentions", "mute":
		return true
	}
	return false
}
