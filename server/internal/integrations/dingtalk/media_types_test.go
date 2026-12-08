package dingtalk

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

func TestCleanDingTalkFilename(t *testing.T) {
	longStem := strings.Repeat("长", 100) // 300 bytes
	for _, tc := range []struct{ name, in, want string }{
		{"directory traversal", "../唯一编号.docx", "唯一编号.docx"},
		{"windows path", `C:\temp\budget.xlsx`, "budget.xlsx"},
		{"control and bidi runes", "a\r\n\x00\u202eb.pdf", "ab.pdf"},
		{"invalid UTF-8", "re\xffport.txt", "report.txt"},
		{"dot dot", "..", ""},
		{"slash", "/", ""},
		{"empty", "", ""},
		{"spaces", "   ", ""},
		{"kept as is", "random-25MB(1).bin", "random-25MB(1).bin"},
		{"UTF-8 kept as is", "中文文件名-测试报告.txt", "中文文件名-测试报告.txt"},
	} {
		if got := cleanDingTalkFilename(tc.in); got != tc.want {
			t.Errorf("%s: clean(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
	withExt := cleanDingTalkFilename(longStem + ".docx")
	if len(withExt) > maxStoredFilenameBytes || !strings.HasSuffix(withExt, ".docx") || !utf8.ValidString(withExt) {
		t.Errorf("long name with extension = %d bytes %q", len(withExt), withExt)
	}
	withoutExt := cleanDingTalkFilename(longStem)
	if len(withoutExt) > maxStoredFilenameBytes || !utf8.ValidString(withoutExt) || !strings.HasPrefix(longStem, withoutExt) {
		t.Errorf("long name without extension = %d bytes", len(withoutExt))
	}
}

func TestDingTalkDisplayNameNeverContainsAMarker(t *testing.T) {
	if got := dingTalkDisplayName("../notes [Image] [File].txt"); got != "notes (Image) (File).txt" {
		t.Fatalf("display name = %q", got)
	}
}

func TestDingTalkMediaContentType(t *testing.T) {
	ogg := append([]byte("OggS"), make([]byte, 32)...)
	for _, tc := range []struct {
		name     string
		res      dingtalkMediaResource
		data     []byte
		response string
		want     string
		accepted bool
	}{
		{"extension is case-insensitive", fileRes("c", "REPORT.DOCX"), []byte("PK\x03\x04"), "application/octet-stream", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", true},
		{"extension wins over the header", fileRes("c", "a.csv"), []byte("a,b"), "text/html", "text/csv", true},
		{"unknown extension sniffs", fileRes("c", "manual"), []byte("%PDF-1.7"), "application/octet-stream", "application/pdf", true},
		{"unknown bytes", fileRes("c", "blob.bin"), []byte{0, 1, 2, 3}, "application/octet-stream", "application/octet-stream", true},
		{"audio header", dingtalkMediaResource{Kind: channel.MsgTypeAudio}, ogg, "audio/ogg; codecs=opus", "audio/ogg", true},
		{"audio sniffed", dingtalkMediaResource{Kind: channel.MsgTypeAudio}, ogg, "application/octet-stream", "audio/ogg", true},
		{"audio unknown", dingtalkMediaResource{Kind: channel.MsgTypeAudio}, []byte{0, 1}, "", "application/octet-stream", true},
		{"video header", dingtalkMediaResource{Kind: channel.MsgTypeVideo}, []byte{0, 1}, "video/mp4", "video/mp4", true},
		{"video unknown", dingtalkMediaResource{Kind: channel.MsgTypeVideo}, []byte{0, 1}, "application/octet-stream", "application/octet-stream", true},
		{"image sniffed, header ignored", imageRes("c"), pngBytes, "text/html", "image/png", true},
		{"image that is not an image", imageRes("c"), svgBytes, "image/png", "text/xml", false},
	} {
		got, ok := dingtalkMediaContentType(tc.res, tc.data, tc.response)
		if ok != tc.accepted || (ok && got != tc.want) {
			t.Errorf("%s: type = %q accepted=%v, want %q accepted=%v", tc.name, got, ok, tc.want, tc.accepted)
		}
	}
}

func TestDingTalkMediaFilename(t *testing.T) {
	for _, tc := range []struct {
		res         dingtalkMediaResource
		index       int
		contentType string
		want        string
	}{
		{fileRes("c", "report.docx"), 0, "application/pdf", "report.docx"},
		{fileRes("c", ""), 1, "application/pdf", "dingtalk-file-2.pdf"},
		{fileRes("c", ""), 0, "application/octet-stream", "dingtalk-file-1"},
		{dingtalkMediaResource{Kind: channel.MsgTypeAudio}, 0, "audio/ogg", "dingtalk-voice-1.ogg"},
		{dingtalkMediaResource{Kind: channel.MsgTypeVideo}, 2, "video/mp4", "dingtalk-video-3.mp4"},
		{imageRes("c"), 0, "image/jpeg", "dingtalk-image-1.jpg"},
	} {
		if got := dingtalkMediaFilename(tc.res, tc.index, tc.contentType); got != tc.want {
			t.Errorf("filename(%+v) = %q, want %q", tc.res, got, tc.want)
		}
	}
}

func TestAnnotateDingTalkMedia(t *testing.T) {
	failure := func(res dingtalkMediaResource, index int, reason mediaFailureReason) mediaFailure {
		res.InlineIndex = index
		return mediaFailure{resource: res, reason: reason}
	}
	for _, tc := range []struct {
		name     string
		text     string
		failures []mediaFailure
		want     string
	}{
		{
			name: "two failures of the same marker",
			text: "[Image]\ntyped [Image]\n[Image]",
			failures: []mediaFailure{
				failure(imageRes("a"), 0, mediaFailureDownload),
				failure(imageRes("b"), 2, mediaFailureOverImageLimit),
			},
			want: "[Image] (not attached: DingTalk download failed)\ntyped [Image]\n[Image] (not attached: over the limit of 4 images per message)",
		},
		{
			name:     "inside a blockquote line",
			text:     "> **Bob:**\n>\n> [File]\n\nplease read",
			failures: []mediaFailure{failure(fileRes("f", "big [1].bin"), 0, mediaFailureTooLarge)},
			want:     "> **Bob:**\n>\n> [File] (not attached: big (1).bin, larger than the 20 MB limit)\n\nplease read",
		},
		{
			name:     "missing occurrence is skipped",
			text:     "[Image]",
			failures: []mediaFailure{failure(imageRes("a"), 3, mediaFailureDownload), failure(dingtalkMediaResource{Kind: channel.MsgTypeVideo}, 0, mediaFailureEmpty)},
			want:     "[Image]",
		},
		{
			name: "mixed kinds",
			text: "[Audio]\nVoice transcript: hi\n[Image]",
			failures: []mediaFailure{
				failure(dingtalkMediaResource{Kind: channel.MsgTypeAudio}, 0, mediaFailureEmpty),
				failure(imageRes("a"), 0, mediaFailureUnsupportedImage),
			},
			want: "[Audio] (not attached: the download was empty)\nVoice transcript: hi\n[Image] (not attached: not a supported image format)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := annotateDingTalkMedia(tc.text, tc.failures)
			if got != tc.want {
				t.Fatalf("annotated = %q, want %q", got, tc.want)
			}
			for _, marker := range []string{dingtalkImagePlaceholder, dingtalkFilePlaceholder, dingtalkAudioPlaceholder, dingtalkVideoPlaceholder} {
				if strings.Count(got, marker) != strings.Count(tc.text, marker) {
					t.Fatalf("annotation changed the number of %s markers", marker)
				}
			}
		})
	}
}

func TestMediaNoticeText(t *testing.T) {
	got := mediaNoticeText([]mediaFailure{
		{resource: fileRes("f", "report.docx"), reason: mediaFailureTooLarge},
		{resource: imageRes("i"), reason: mediaFailureOverImageLimit},
		{resource: dingtalkMediaResource{Kind: channel.MsgTypeAudio}, reason: mediaFailureDownload},
		{resource: dingtalkMediaResource{Kind: channel.MsgTypeVideo}, reason: mediaFailureEmpty},
		{resource: fileRes("f", ""), reason: mediaFailureDownload},
	})
	want := "⚠️ Not passed to the agent:\n- report.docx: larger than the 20 MB limit\n- Image: over the limit of 4 images per message\n- Voice message: DingTalk download failed\n- Video: the download was empty\n- File: DingTalk download failed"
	if got != want {
		t.Fatalf("notice = %q, want %q", got, want)
	}
}
