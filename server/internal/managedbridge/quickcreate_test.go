package managedbridge

import "testing"

func TestParseIssueDraft(t *testing.T) {
	for _, tc := range []struct {
		name, output, agent, wantError string
		want                           IssueDraft
	}{
		{"fenced", "draft:\n```json\n{\"title\":\" T \",\"description\":\" {context} \",\"priority\":\"high\"}\n```", "Qoder", "", IssueDraft{"T", " {context} ", "high"}},
		{"unrecognized priority", `{"title":"T","priority":"P1"}`, "Agents API", "", IssueDraft{Title: "T"}},
		{"malformed", `{"title":}`, "Qoder", "the Qoder agent did not return an issue draft", IssueDraft{}},
		{"missing title", `{"title":"  "}`, "Agents API", "the Agents API agent returned an issue draft without a title", IssueDraft{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseIssueDraft(tc.output, tc.agent)
			if tc.wantError != "" {
				if err == nil || err.Error() != tc.wantError {
					t.Fatalf("error = %v, want %q", err, tc.wantError)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}
