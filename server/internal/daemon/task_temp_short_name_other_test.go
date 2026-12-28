//go:build !windows

package daemon

import "testing"

// 8.3 short names exist only on Windows; see the Windows variant.
func testTaskTempDirUsesLongNameForShortNameHostTemp(t *testing.T) {
	t.Skip("8.3 short names are Windows-only")
}
