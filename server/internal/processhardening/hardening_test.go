package processhardening

import "testing"

func TestApplyHonoursOptOut(t *testing.T) {
	for _, v := range []string{"1", "true", "TRUE", " true "} {
		res, err := Apply(func(key string) string {
			if key == EnvAllowDump {
				return v
			}
			return ""
		})
		if err != nil || !res.Skipped {
			t.Fatalf("Apply with %s=%q = %+v, %v; want skipped", EnvAllowDump, v, res, err)
		}
	}
}

func TestAllowDumpRejectsNonBooleans(t *testing.T) {
	for _, v := range []string{"", "0", "false", "yes", "maybe"} {
		if allowDump(v) {
			t.Fatalf("allowDump(%q) = true", v)
		}
	}
}
