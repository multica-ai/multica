package handler

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func readRuntimeDiskStatus(t *testing.T, runtimeID string) *protocol.DaemonDiskStatus {
	t.Helper()
	var raw []byte
	if err := testPool.QueryRow(context.Background(),
		`SELECT metadata->'disk' FROM agent_runtime WHERE id = $1`, runtimeID,
	).Scan(&raw); err != nil {
		t.Fatalf("read metadata.disk: %v", err)
	}
	if raw == nil {
		return nil
	}
	var status protocol.DaemonDiskStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		t.Fatalf("decode metadata.disk %s: %v", raw, err)
	}
	return &status
}

func TestRecordRuntimeDiskStatus_StoresReportsAndAnnouncesLevelChanges(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)

	h := *testHandler
	h.Bus = events.New()
	h.runtimeDiskStatus = newRuntimeDiskStatusCache()
	var refreshes []events.Event
	h.Bus.Subscribe(protocol.EventDaemonRegister, func(event events.Event) {
		refreshes = append(refreshes, event)
	})
	ctx := context.Background()

	ok := &protocol.DaemonDiskStatus{Level: protocol.DaemonDiskLevelOK, LowThresholdBytes: 5 << 30, CriticalThresholdBytes: 1 << 30}
	h.recordRuntimeDiskStatus(ctx, runtimeID, ok)
	if got := readRuntimeDiskStatus(t, runtimeID); got == nil || *got != *ok {
		t.Fatalf("metadata.disk after first ok report = %+v, want %+v", got, ok)
	}
	if len(refreshes) != 0 {
		t.Fatalf("a first ok report published %d refreshes, want none", len(refreshes))
	}

	low := &protocol.DaemonDiskStatus{Level: protocol.DaemonDiskLevelLow, FreeBytes: 3 << 30, TotalBytes: 100 << 30, LowThresholdBytes: 5 << 30, CriticalThresholdBytes: 1 << 30}
	h.recordRuntimeDiskStatus(ctx, runtimeID, low)
	if got := readRuntimeDiskStatus(t, runtimeID); got == nil || *got != *low {
		t.Fatalf("metadata.disk after low report = %+v, want %+v", got, low)
	}
	if len(refreshes) != 1 || refreshes[0].WorkspaceID != testWorkspaceID {
		t.Fatalf("entering low published %+v, want one refresh for the runtime's workspace", refreshes)
	}

	lower := *low
	lower.FreeBytes = 2 << 30
	h.recordRuntimeDiskStatus(ctx, runtimeID, &lower)
	if got := readRuntimeDiskStatus(t, runtimeID); got == nil || got.FreeBytes != lower.FreeBytes {
		t.Fatalf("metadata.disk after a lower reading = %+v, want free %d", got, lower.FreeBytes)
	}
	if len(refreshes) != 1 {
		t.Fatalf("a reading at the same level published %d refreshes in total, want 1", len(refreshes))
	}

	h.recordRuntimeDiskStatus(ctx, runtimeID, ok)
	if len(refreshes) != 2 {
		t.Fatalf("recovering to ok published %d refreshes in total, want 2", len(refreshes))
	}

	h.recordRuntimeDiskStatus(ctx, runtimeID, &protocol.DaemonDiskStatus{Level: "unknown"})
	if got := readRuntimeDiskStatus(t, runtimeID); got == nil || *got != *ok {
		t.Fatalf("metadata.disk after an unknown level = %+v, want the ok report kept", got)
	}
}

func TestRecordRuntimeDiskStatus_SkipsUnchangedReportWithinRewriteWindow(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
	h := *testHandler
	h.Bus = events.New()
	h.runtimeDiskStatus = newRuntimeDiskStatusCache()
	ctx := context.Background()

	low := &protocol.DaemonDiskStatus{Level: protocol.DaemonDiskLevelLow, FreeBytes: 3 << 30, LowThresholdBytes: 5 << 30}
	h.recordRuntimeDiskStatus(ctx, runtimeID, low)
	// Registration overwrites metadata. Inside the rewrite window this
	// instance still treats the same report as stored.
	if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET metadata = '{}' WHERE id = $1`, runtimeID); err != nil {
		t.Fatalf("clear metadata: %v", err)
	}
	h.recordRuntimeDiskStatus(ctx, runtimeID, low)
	if got := readRuntimeDiskStatus(t, runtimeID); got != nil {
		t.Fatalf("unchanged report inside the rewrite window wrote %+v, want no write", got)
	}

	h.runtimeDiskStatus.entries[runtimeID] = runtimeDiskStatusEntry{report: mustJSON(t, low), written: time.Now().Add(-runtimeDiskStatusRewriteAfter)}
	h.recordRuntimeDiskStatus(ctx, runtimeID, low)
	if got := readRuntimeDiskStatus(t, runtimeID); got == nil || *got != *low {
		t.Fatalf("report past the rewrite window = %+v, want it stored again", got)
	}
}

func TestDaemonHeartbeatStoresDiskStatus(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
	h := *testHandler
	h.runtimeDiskStatus = newRuntimeDiskStatusCache()
	critical := &protocol.DaemonDiskStatus{Level: protocol.DaemonDiskLevelCritical, FreeBytes: 500 << 20, TotalBytes: 100 << 30, LowThresholdBytes: 5 << 30, CriticalThresholdBytes: 1 << 30}
	if _, _, err := h.processHeartbeat(context.Background(), runtimeID, protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID, Disk: critical}); err != nil {
		t.Fatalf("processHeartbeat: %v", err)
	}
	if got := readRuntimeDiskStatus(t, runtimeID); got == nil || *got != *critical {
		t.Fatalf("metadata.disk = %+v, want %+v", got, critical)
	}
}
