package daemon

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMaintenanceAndDiskClaimPausesCompose(t *testing.T) {
	for _, diskFirst := range []bool{false, true} {
		name := "resume_maintenance_first"
		if diskFirst {
			name = "recover_disk_first"
		}
		t.Run(name, func(t *testing.T) {
			d := New(Config{
				StartPaused:                true,
				GCDiskCriticalWatermark:    5 * testGiB,
				GCDiskCriticalWatermarkSet: true,
			}, slog.New(slog.NewTextHandler(noopWriter{}, nil)))
			d.updateDiskClaimPause(testGiB, 1000*testGiB)
			d.ready.Store(true)

			call := func(handler http.HandlerFunc, method, path string) map[string]any {
				t.Helper()
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
				var got map[string]any
				if rec.Code != http.StatusOK {
					t.Fatalf("%s %s: got HTTP %d, want 200: %s", method, path, rec.Code, rec.Body)
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("%s %s: decode JSON: %v", method, path, err)
				}
				return got
			}
			assertState := func(wantMaintenance, wantDisk bool) {
				t.Helper()
				drain := call(d.drainHandler(), http.MethodGet, "/drain")
				health := call(d.healthHandler(time.Now()), http.MethodGet, "/health")
				wantStatus := "running"
				if wantMaintenance {
					wantStatus = "drained"
				}
				if drain["status"] != wantStatus || (drain["started_paused"] == true) != wantMaintenance {
					t.Errorf("maintenance state = %v, want %s (started paused: %v)", drain, wantStatus, wantMaintenance)
				}
				if health["status"] != "running" {
					t.Errorf("health status = %v, want running during either pause", health["status"])
				}
				diskReason, _ := health["claims_paused_reason"].(string)
				drainReason, _ := drain["claims_paused_reason"].(string)
				if (diskReason != "") != wantDisk || drainReason != diskReason {
					t.Errorf("disk reasons: /health=%q /drain=%q, want same reason (paused: %v)", diskReason, drainReason, wantDisk)
				}
				admitted := d.tryEnterClaim()
				if admitted {
					d.exitClaim()
				}
				if admitted != !(wantMaintenance || wantDisk) {
					t.Errorf("claim admitted = %v (maintenance pause: %v, disk pause: %v)", admitted, wantMaintenance, wantDisk)
				}
			}

			assertState(true, true)
			if diskFirst {
				d.updateDiskClaimPause(10*testGiB, 1000*testGiB)
				assertState(true, false)
				call(d.resumeHandler(), http.MethodPost, "/resume")
			} else {
				resume := call(d.resumeHandler(), http.MethodPost, "/resume")
				if reason, _ := resume["claims_paused_reason"].(string); reason == "" {
					t.Error("resume response did not report that disk pressure still blocks claims")
				}
				assertState(false, true)
				d.updateDiskClaimPause(10*testGiB, 1000*testGiB)
			}
			assertState(false, false)
		})
	}
}
