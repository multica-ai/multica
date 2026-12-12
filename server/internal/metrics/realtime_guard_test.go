package metrics

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/prometheus/client_golang/prometheus"
)

func TestRealtimeCollector_ExposesFrameGuardMetrics(t *testing.T) {
	m := &realtime.Metrics{}
	m.TaskMessageTruncatedTotal.Add(4)
	m.RecordRedisOversizedFrame("comment:created")
	m.RecordRedisOversizedFrame("comment:created")
	m.RecordRedisOversizedFrame("issue:updated")
	m.RecordRedisOversizedFrame("")

	snap := m.Snapshot()
	if got, _ := snap["task_message_truncated_total"].(int64); got != 4 {
		t.Fatalf("snapshot task_message_truncated_total = %v, want 4", snap["task_message_truncated_total"])
	}
	redisSnap := snap["redis"].(map[string]any)
	oversizedSnap := redisSnap["oversized_frames_total"].(map[string]int64)
	if oversizedSnap["comment:created"] != 2 || oversizedSnap["issue:updated"] != 1 || oversizedSnap["unknown"] != 1 {
		t.Fatalf("snapshot oversized_frames_total = %v", oversizedSnap)
	}

	reg := prometheus.NewRegistry()
	if err := reg.Register(NewRealtimeCollector(m)); err != nil {
		t.Fatalf("register RealtimeCollector: %v", err)
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}

	var gotTruncated float64
	oversized := map[string]float64{}
	for _, mf := range families {
		switch mf.GetName() {
		case "multica_realtime_task_message_truncated_total":
			if len(mf.GetMetric()) == 1 {
				gotTruncated = mf.GetMetric()[0].GetCounter().GetValue()
			}
		case "multica_realtime_redis_oversized_frames_total":
			for _, metric := range mf.GetMetric() {
				for _, lp := range metric.GetLabel() {
					if lp.GetName() == "event_type" {
						oversized[lp.GetValue()] = metric.GetCounter().GetValue()
					}
				}
			}
		}
	}
	if gotTruncated != 4 {
		t.Fatalf("multica_realtime_task_message_truncated_total = %v, want 4", gotTruncated)
	}
	if oversized["comment:created"] != 2 || oversized["issue:updated"] != 1 || oversized["unknown"] != 1 {
		t.Fatalf("multica_realtime_redis_oversized_frames_total = %v, want comment:created=2 issue:updated=1 unknown=1", oversized)
	}
}
