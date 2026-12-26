package connectedapps

import (
	"testing"
	"time"
)

type passthroughSealer struct{}

func (passthroughSealer) Seal(p []byte) ([]byte, error) { return append([]byte(nil), p...), nil }
func (passthroughSealer) Open(c []byte) ([]byte, error) { return append([]byte(nil), c...), nil }

func TestRemoteState_DesktopRoundTrip(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	svc := &Service{
		now: func() time.Time { return now },
		remote: &remoteSupport{
			box: passthroughSealer{},
		},
	}

	sealed, err := svc.sealState(remoteState{
		App:       "mobbin",
		Scope:     ScopePersonal,
		Owner:     "11111111-1111-1111-1111-111111111111",
		Actor:     "11111111-1111-1111-1111-111111111111",
		Client:    "22222222-2222-2222-2222-222222222222",
		Verifier:  "pkce-verifier",
		ReturnTo:  "/acme/apps",
		Desktop:   true,
		Workspace: "33333333-3333-3333-3333-333333333333",
		Exp:       now.Add(5 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("sealState: %v", err)
	}
	got, err := svc.openState(sealed)
	if err != nil {
		t.Fatalf("openState: %v", err)
	}
	if !got.Desktop || got.ReturnTo != "/acme/apps" || got.App != "mobbin" {
		t.Fatalf("openState = %+v, want Desktop=true ReturnTo=/acme/apps App=mobbin", got)
	}
}
