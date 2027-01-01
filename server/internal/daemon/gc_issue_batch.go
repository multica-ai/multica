package daemon

import "strings"

const supersededGCTaskBatchSize = 100

type issueGCRequestBatch struct {
	issueIDs []string
	taskIDs  []string
}

// Issue-only callers retain the existing deduplication. Superseded checks also
// bound task IDs per request, even when one issue has thousands of old runs.
func issueGCRequestBatches(candidates []gcCandidate, includeTasks bool) []issueGCRequestBatch {
	limit := issueGCBatchSize
	if includeTasks {
		limit = supersededGCTaskBatchSize
	}
	var batches []issueGCRequestBatch
	var batch issueGCRequestBatch
	seen := make(map[string]bool)
	flush := func() {
		batches = append(batches, batch)
		batch = issueGCRequestBatch{}
		if includeTasks {
			clear(seen)
		}
	}
	count := 0
	for _, candidate := range candidates {
		issueID := strings.TrimSpace(candidate.meta.IssueID)
		if !includeTasks && seen[issueID] {
			continue
		}
		if !seen[issueID] {
			batch.issueIDs = append(batch.issueIDs, issueID)
			seen[issueID] = true
		}
		if includeTasks {
			if taskID := strings.TrimSpace(candidate.meta.TaskID); taskID != "" {
				batch.taskIDs = append(batch.taskIDs, taskID)
			}
			count++
		} else {
			count = len(batch.issueIDs)
		}
		if count == limit {
			flush()
			count = 0
		}
	}
	if len(batch.issueIDs) > 0 {
		flush()
	}
	return batches
}
