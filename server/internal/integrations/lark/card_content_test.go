package lark

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func testCardImage(key, label string) string {
	if label == "" {
		return "{" + key + "}"
	}
	return "{" + key + "|" + label + "}"
}

func TestFlattenCardContentReplyCardWithPatchedImages(t *testing.T) {
	// The exact shape markdownCardJSON writes after mixedMediaMarkdown has
	// patched two uploaded images into the reply.
	content, err := markdownCardJSON(mixedMediaMarkdown(prependMarkdownMention("ou_asker", "Step one\n\n![chart](https://x/chart.png)\n\nStep two"), []uploadedCardImage{
		{id: "a1", url: "https://x/chart.png", name: "chart.png", key: "img_v3_chart"},
		{id: "a2", url: "https://x/extra.png", name: "extra [v2].png", key: "img_v3_extra"},
	}), "")
	if err != nil {
		t.Fatal(err)
	}
	got := flattenCardContent(content, testCardImage)
	if !strings.Contains(got, "Step one") || !strings.Contains(got, "Step two") {
		t.Fatalf("reply text lost: %q", got)
	}
	// Inline images keep the reply's alt text; appended ones carry the
	// attachment name, escaped by mixedMediaMarkdown and unescaped here.
	if !strings.Contains(got, "{img_v3_chart|chart}") || !strings.Contains(got, "{img_v3_extra|extra [v2].png}") {
		t.Fatalf("patched images not rendered as markers: %q", got)
	}
	if strings.Contains(got, "](img_") {
		t.Fatalf("raw image markdown leaked: %q", got)
	}
}

func TestFlattenCardContentKeepsImageSyntaxInCode(t *testing.T) {
	md := "Embed with `![inline](img_inline_code)` or:\n\n```\n![fenced](img_fenced_code)\n```\n\nEscaped \\![esc](img_escaped)\n\n![real](img_real)"
	content, err := markdownCardJSON(md, "")
	if err != nil {
		t.Fatal(err)
	}
	got := flattenCardContent(content, testCardImage)
	for _, verbatim := range []string{"`![inline](img_inline_code)`", "![fenced](img_fenced_code)", "\\![esc](img_escaped)"} {
		if !strings.Contains(got, verbatim) {
			t.Fatalf("code or escaped image syntax rewritten, want %q in %q", verbatim, got)
		}
	}
	if !strings.Contains(got, "{img_real|real}") || strings.Count(got, "{img_") != 1 {
		t.Fatalf("only the rendered image should become a marker: %q", got)
	}
}

func TestFlattenCardContentNestedImageLabelStaysAltText(t *testing.T) {
	for _, md := range []string{
		"![see ![inner](img_inner)](img\\_outer)",
		"![see ![inner](img_inner)](https://x/outer.png)",
	} {
		content, err := markdownCardJSON(md, "")
		if err != nil {
			t.Fatal(err)
		}
		got := flattenCardContent(content, testCardImage)
		if strings.Contains(got, "{img_inner") {
			t.Fatalf("image inside alt text became a marker for %q: %q", md, got)
		}
	}
	content, err := markdownCardJSON("![see ![inner](img_inner)](img_outer)", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := flattenCardContent(content, testCardImage); strings.Count(got, "{img_") != 1 || !strings.Contains(got, "{img_outer|") {
		t.Fatalf("only the outer image should become a marker: %q", got)
	}
}

func TestFlattenCardContentSchemaOneInOrder(t *testing.T) {
	raw := `{
		"config": {"wide_screen_mode": true, "summary": {"content": "push preview"}},
		"header": {"title": {"tag": "plain_text", "content": "Deploy report"}},
		"i18n_elements": {"en_us": [{"tag": "markdown", "content": "duplicate"}]},
		"elements": [
			{"tag": "div", "text": {"tag": "lark_md", "content": "**ok** first"}},
			{"tag": "img", "img_key": "img_inline", "alt": {"tag": "plain_text", "content": "alt text"}},
			{"tag": "hr"},
			{"tag": "column_set", "columns": [{"tag": "column", "elements": [{"tag": "markdown", "content": "in column"}]}]},
			{"tag": "action", "actions": [{"tag": "button", "text": {"tag": "plain_text", "content": "Approve"}}]},
			{"tag": "note", "elements": [{"tag": "plain_text", "content": "last"}]}
		]
	}`
	want := "Deploy report\n**ok** first\n{img_inline}\n---\nin column\nlast"
	if got := flattenCardContent(raw, testCardImage); got != want {
		t.Fatalf("flatten = %q, want %q", got, want)
	}
}

func TestFlattenCardContentReceiveShape(t *testing.T) {
	raw := `{"title":"Heads up","elements":[[{"tag":"text","text":"see"},{"tag":"a","text":"doc","href":"https://d"}],[{"tag":"img","image_key":"img_r"}]]}`
	want := "Heads up\nsee doc (https://d)\n{img_r}"
	if got := flattenCardContent(raw, testCardImage); got != want {
		t.Fatalf("flatten = %q, want %q", got, want)
	}
}

func TestFlattenCardContentUnreadable(t *testing.T) {
	for _, raw := range []string{"", "not json", `"string"`, `{"schema":"2.0","body":{"elements":[]}}`} {
		if got := flattenCardContent(raw, testCardImage); got != "" {
			t.Fatalf("flatten(%q) = %q, want empty", raw, got)
		}
	}
}

func ownReplyCard(t *testing.T, id, sender string) LarkMessage {
	t.Helper()
	content, err := markdownCardJSON(mixedMediaMarkdown("Here is the chart\n\n![chart](https://x/c.png)", []uploadedCardImage{{id: "a1", url: "https://x/c.png", name: "chart.png", key: "img_v3_chart"}}), "")
	if err != nil {
		t.Fatal(err)
	}
	return LarkMessage{MessageID: id, MessageType: "interactive", SenderID: sender, SenderType: "app", CreateTime: "1000", Content: content}
}

func TestContextMediaQuotedOwnCardRestoresTextAndImage(t *testing.T) {
	for _, kind := range []string{"quote", "quoted-forward"} {
		t.Run(kind, func(t *testing.T) {
			fake := newEnricherFake()
			card := ownReplyCard(t, "om_card", "a") // enrich() runs as app "a"
			in := InboundMessage{MessageID: "om_trigger", MessageType: "text", Body: "expand point two", ChatID: "oc_group", ChatType: ChatTypeGroup}
			owner := card.MessageID
			if kind == "quote" {
				in.ParentID = card.MessageID
				fake.byID[card.MessageID] = []LarkMessage{card}
			} else {
				owner = "om_forward"
				in.ParentID = owner
				fake.byID[owner] = []LarkMessage{{MessageID: owner, MessageType: "merge_forward"}, card}
			}
			out := enrich(t, fake, in, InboundEnricherConfig{})
			if strings.Contains(out.Body, "[interactive card]") || !strings.Contains(out.Body, "Here is the chart") {
				t.Fatalf("card text not restored: %s", out.Body)
			}
			if len(out.ContextMedia) != 1 {
				t.Fatalf("context media = %+v, want the card image", out.ContextMedia)
			}
			media := out.ContextMedia[0]
			if media.FetchType != larkFetchTypeBotImage || media.ResourceKey != "img_v3_chart" || media.MessageID != owner {
				t.Fatalf("card image media = %+v", media)
			}
			if !strings.Contains(out.Body, media.Placeholder+" (chart)") {
				t.Fatalf("image marker missing from card text: %s", out.Body)
			}
			api := &fakeSender{downloaded: DownloadedResource{Data: []byte("png"), ContentType: "image/png"}}
			got := resolveContextMedia(t, out, api, &fakeMediaStorage{}, &fakeMediaLedger{})
			if len(api.downloadCalls) != 1 || api.downloadCalls[0].Type != larkFetchTypeBotImage || api.downloadCalls[0].FileKey != "img_v3_chart" || len(got.MediaRefs) != 1 {
				t.Fatalf("card image not fetched through the image endpoint: calls=%+v refs=%+v", api.downloadCalls, got.MediaRefs)
			}
		})
	}
}

func TestContextMediaOwnCardCodeExampleQueuesNoDownload(t *testing.T) {
	content, err := markdownCardJSON("Use this syntax:\n\n```\n![chart](img_v3_example)\n```", "")
	if err != nil {
		t.Fatal(err)
	}
	fake := newEnricherFake()
	fake.byID["om_card"] = []LarkMessage{{MessageID: "om_card", MessageType: "interactive", SenderID: "a", SenderType: "app", Content: content}}
	out := enrich(t, fake, InboundMessage{MessageID: "om_trigger", MessageType: "text", Body: "explain", ParentID: "om_card"}, InboundEnricherConfig{})
	if !strings.Contains(out.Body, "![chart](img_v3_example)") || len(out.ContextMedia) != 0 {
		t.Fatalf("code example became an attachment: body=%s media=%+v", out.Body, out.ContextMedia)
	}
}

func TestContextMediaForeignCardKeepsTextWithoutImages(t *testing.T) {
	fake := newEnricherFake()
	fake.byID["om_card"] = []LarkMessage{ownReplyCard(t, "om_card", "cli_other_app")}
	out := enrich(t, fake, InboundMessage{MessageID: "om_trigger", MessageType: "text", Body: "what is this", ParentID: "om_card"}, InboundEnricherConfig{})
	if !strings.Contains(out.Body, "Here is the chart") || !strings.Contains(out.Body, "[Image: unavailable] (chart)") {
		t.Fatalf("foreign card should keep text and an unavailable image: %s", out.Body)
	}
	if len(out.ContextMedia) != 0 {
		t.Fatalf("foreign card image was queued for download: %+v", out.ContextMedia)
	}
}

func TestContextMediaUnreadableCardKeepsPlaceholder(t *testing.T) {
	fake := newEnricherFake()
	fake.byID["om_card"] = []LarkMessage{{MessageID: "om_card", MessageType: "interactive", SenderID: "a", SenderType: "app", Content: `{"schema":"2.0","body":{"elements":[]}}`}}
	out := enrich(t, fake, InboundMessage{MessageID: "om_trigger", MessageType: "text", Body: "?", ParentID: "om_card"}, InboundEnricherConfig{})
	if !strings.Contains(out.Body, "[interactive card]") {
		t.Fatalf("unreadable card lost its placeholder: %s", out.Body)
	}
}

func TestContextMediaRecentContextStillDropsBotCards(t *testing.T) {
	fake := newEnricherFake()
	fake.byChat["oc_group"] = []LarkMessage{
		ownReplyCard(t, "om_card", "a"),
		{MessageID: "om_user", MessageType: "text", SenderID: "ou_u", SenderType: "user", CreateTime: "1500", Content: `{"text":"hello"}`},
	}
	out := enrich(t, fake, InboundMessage{MessageID: "om_trigger", MessageType: "text", Body: "hi", ChatID: "oc_group", ChatType: ChatTypeGroup, AddressedToBot: true, CreateTime: "2000"}, InboundEnricherConfig{RecentContextSize: 5})
	if strings.Contains(out.Body, "Here is the chart") || len(out.ContextMedia) != 0 || !strings.Contains(out.Body, "hello") {
		t.Fatalf("automatic recent context changed for bot cards: %s", out.Body)
	}
}

func TestHTTPClient_DownloadBotImageUsesImageEndpoint(t *testing.T) {
	fake := newLarkFake(t)
	fake.stubToken("tok_resource", 7200)
	fake.mux.HandleFunc("/open-apis/im/v1/images/img_v3_chart", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("image endpoint got query %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("png"))
	})
	c := newTestClient(fake, time.Now)

	got, err := c.DownloadMessageResource(context.Background(), testCreds(), DownloadResourceParams{
		MessageID: "om_card",
		FileKey:   "img_v3_chart",
		Type:      larkFetchTypeBotImage,
	})
	if err != nil {
		t.Fatalf("download bot image: %v", err)
	}
	if string(got.Data) != "png" || got.ContentType != "image/png" {
		t.Fatalf("download = %+v", got)
	}
}
