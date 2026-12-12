package express

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

const testSender = "ab103983-6001-44e9-889e-d55feb295494"
const testSyncID = "a465f0f3-1354-491c-8f11-f400164295cb"

func testCommandBody(chatType, body, entities, attachments string) string {
	text, _ := json.Marshal(body)
	return `{"bot_id":"` + testBot + `","sync_id":"` + testSyncID + `","proto_version":4,"command":{"command_type":"user","body":` + string(text) +
		`},"from":{"user_huid":"` + testSender + `","group_chat_id":"` + testChat + `","chat_type":"` + chatType + `"},"entities":` + entities + `,"attachments":` + attachments + `}`
}

func TestNormalizeBotXCommand(t *testing.T) {
	mentionID := "c06a96fa-7881-0bb6-0e0b-0af72fe3683f"
	marker := "@{mention:" + mentionID + "}"
	mention := `[{"type":"mention","data":{"mention_type":"user","mention_id":"` + mentionID + `","mention_data":{"user_huid":"` + testBot + `"}}}]`
	for _, test := range []struct {
		name, chatType, body, entities, attachments string
		wantText                                    string
		wantKind                                    channel.ChatType
		mediaOnly                                   bool
	}{
		{"DM text", "chat", "Hello", "[]", "[]", "Hello", channel.ChatTypeP2P, false},
		{"group mention", "group_chat", marker + " /new Hello", mention, "[]", "/new Hello", channel.ChatTypeGroup, false},
		{"unaddressed group", "group_chat", "Hello", "[]", "[]", "", "", false},
		{"unverified marker", "group_chat", marker + " Hello", "[]", "[]", "", "", false},
		{"contact mention", "group_chat", marker + " Hello", strings.Replace(mention, `"mention_type":"user"`, `"mention_type":"contact"`, 1), "[]", "", "", false},
		{"media only", "chat", "", "[]", `[{"type":"image"}]`, "[" + unsupportedMedia + "]", channel.ChatTypeP2P, true},
		{"text with file", "chat", "Hello", "[]", `[{"type":"image"}]`, "Hello", channel.ChatTypeP2P, false},
		{"link preview", "chat", "Hello", "[]", `[{"type":"link"}]`, "Hello", channel.ChatTypeP2P, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var cmd command
			if err := json.Unmarshal([]byte(testCommandBody(test.chatType, test.body, test.entities, test.attachments)), &cmd); err != nil {
				t.Fatal(err)
			}
			job, err := cmd.normalize(dbid.NewV7(), time.Now())
			if err != nil || job.Text != test.wantText || job.Source.ChatType != test.wantKind || job.SkipAgentRun != test.mediaOnly {
				t.Fatalf("unexpected command: %+v, %v", job, err)
			}
			if test.wantKind != "" && (job.Source.SenderID != testSender || job.Source.ChatID != testChat || job.MessageID != testSyncID) {
				t.Fatalf("unexpected command identity: %+v", job)
			}
		})
	}
}

func TestServerOriginValidation(t *testing.T) {
	for _, address := range []string{
		"http://cts.example.com", "https://localhost", "https://127.0.0.1", "https://foo.localhost",
		"https://cts.example.com@attacker.example.com", "https://cts.example.com/?secret=123",
		"https://cts.example.com#fragment", "https://cts.example.com/api", "https://cts.example.com:22",
	} {
		if _, err := normalizeServer(address); err == nil {
			t.Errorf("accepted %s", address)
		}
	}
	if got, err := normalizeServer("https://CTS.Example.COM:443/"); err != nil || got != "https://cts.example.com" {
		t.Fatalf("normalized server = %q, %v", got, err)
	}
	for _, address := range []string{"127.0.0.1", "192.168.1.1", "169.254.169.254", "100.100.100.200", "::ffff:127.0.0.1", "64:ff9b::a9fe:a9fe", "fe80::1"} {
		if isPublicIP(netip.MustParseAddr(address)) {
			t.Errorf("accepted nonpublic dial address %s", address)
		}
	}
}

func TestTextChunksKeepUnicode(t *testing.T) {
	payload := strings.Repeat("𐐷", maxTextRunes) + "tail"
	chunks := splitText(payload)
	if len(chunks) != 2 || chunks[1] != "tail" || strings.Join(chunks, "") != payload {
		t.Fatalf("chunk split lost text")
	}
}

func TestPrivateCTSRequiresExactOperatorHost(t *testing.T) {
	addrs := []netip.Addr{netip.MustParseAddr("10.12.0.2"), netip.MustParseAddr("fd12::1")}
	if canDialCTS("cts.example.com", addrs, privateCTSHosts("")) {
		t.Fatal("private CTS accepted without operator allowlist")
	}
	hosts := privateCTSHosts("CTS.example.com, *.example.com, https://wrong.example.com")
	if !canDialCTS("cts.example.com", addrs, hosts) {
		t.Fatal("operator-approved private CTS rejected")
	}
	for _, host := range []string{"not-cts.example.com", "cts.example.com.evil.test", "wrong.example.com"} {
		if canDialCTS(host, addrs, hosts) {
			t.Fatalf("private resolution permitted for %s", host)
		}
	}
	for _, addr := range []string{"127.0.0.1", "169.254.169.254", "::1", "fe80::1"} {
		if canDialCTS("cts.example.com", []netip.Addr{netip.MustParseAddr(addr)}, hosts) {
			t.Fatalf("special-purpose address permitted for trusted host: %s", addr)
		}
	}
}
