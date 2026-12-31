package util

import "testing"

func TestActiveSkillRefCommonMarkContexts(t *testing.T) {
	cases := []struct {
		name, markdown string
		want           bool
	}{
		{"indented code", "    [$review](slash://skill/s1)", false},
		{"tab-indented code", "\t[$review](slash://skill/s1)", false},
		{"lazy blockquote", "> Example\n[$review](slash://skill/s1)", false},
		{"longer ticks", "`example `` [$review](slash://skill/s1) `", false},
		{"escaped opener", "\\[$review](slash://skill/s1)", false},
		{"HTML comment", "<!-- [$review](slash://skill/s1) -->", false},
		{"escaped image", "\\![$review](slash://skill/s1)", true},
		{"reference syntax", "[$review][skill]\n\n[skill]: slash://skill/s1", false},
		{"bare skill URL", "<slash://skill/s1>", false},
		{"plain label", "[review](slash://skill/s1)", false},
		{"nested fence", "- Example\n\n  ```md\n  [$review](slash://skill/s1)\n  ```", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasActiveSkillRef(tc.markdown); got != tc.want {
				t.Fatalf("HasActiveSkillRef(%q) = %v, want %v", tc.markdown, got, tc.want)
			}
		})
	}
}
