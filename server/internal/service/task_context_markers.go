package service

import "encoding/json"

// ReconcileOnlyCommentIDs reads the comment ids a planned registration parked
// for completion reconciliation: they stay in coalesced_comment_ids so the
// replay sees them, while this marker keeps any later claim or rerun from
// delivering them to a run whose squad scope they do not share. Shared by the
// claim path (which skips them at delivery) and the rerun path (which drops
// them from the copied comment plan); the handler's decode delegates here so
// the context schema has one definition.
func ReconcileOnlyCommentIDs(raw []byte) map[string]struct{} {
	if len(raw) == 0 {
		return nil
	}
	var taskContext struct {
		ReconcileOnly []string `json:"reconcile_only_comment_ids"`
	}
	if err := json.Unmarshal(raw, &taskContext); err != nil || len(taskContext.ReconcileOnly) == 0 {
		return nil
	}
	parked := make(map[string]struct{}, len(taskContext.ReconcileOnly))
	for _, id := range taskContext.ReconcileOnly {
		parked[id] = struct{}{}
	}
	return parked
}
