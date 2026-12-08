package taskfailure

import "regexp"

// Qoder (and similar ACP wrappers) append usage accounting to the error as a
// JSON object, for example:
//
//	(code=500, data={"_meta":{"quota":{"total_credits":"...","credits_by_model":{"ultimate":"..."}}}})
//
// Those keys are usage metadata, not an exhaustion verdict. The substring
// rules in Classify match "quota" and "credits" anywhere, so this blob alone
// labels an unrelated failure (such as an empty assistant completion with
// HTTP 500) as agent_error.provider_quota_limit. See GH #12221.
//
// Only the metadata key spellings are removed. A provider sentence such as
// "quota exceeded" or "0 credits remaining" is left intact.
var quotaUsageMetadataKeyRe = regexp.MustCompile(`(?i)"quota"[[:space:]]*:|total_credits|credits_by_model`)

func WithoutQuotaUsageMetadata(raw string) string {
	return quotaUsageMetadataKeyRe.ReplaceAllString(raw, "")
}

func hasQuotaUsageMetadata(raw string) bool {
	return quotaUsageMetadataKeyRe.MatchString(raw)
}
