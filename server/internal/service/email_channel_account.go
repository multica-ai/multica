package service

import (
	"fmt"
	"html"
	"strings"
	"time"
)

// ChannelAccountLinkedEmail is the input of SendChannelAccountLinkedEmail.
type ChannelAccountLinkedEmail struct {
	To       string
	Language string
	// Platform is the channel type stored on the binding ("slack", "feishu").
	Platform string
	// AccountID is the platform's own id. AccountName may be empty.
	AccountID     string
	AccountName   string
	WorkspaceName string
	At            time.Time
	// SettingsURL opens the list the account can be unlinked from. Empty when
	// the deployment has no app URL; the notice then only names the page.
	SettingsURL string
}

// SendChannelAccountLinkedEmail tells the account owner that a chat account
// can now act as them, and where to undo it.
func (s *EmailService) SendChannelAccountLinkedEmail(msg ChannelAccountLinkedEmail) error {
	subject, body := buildChannelAccountLinkedEmail(msg)
	return s.deliverAccountEmail(OutboundEmail{To: msg.To, Subject: subject, HTML: body},
		fmt.Sprintf("[DEV] Chat account linked notice (%s) to %s", msg.Platform, msg.To))
}

type channelAccountEmailCopy struct {
	lang       string
	subject    string // %s: platform
	title      string // %s: platform
	intro      string // %s: email
	platform   string
	account    string
	workspace  string
	time       string
	button     string
	notYou     string
	notYouDo   string // %s: support email
	footer     string // %s: email
	timeLayout string
	// platforms overrides channelPlatformNames where the language has its own
	// product name.
	platforms map[string]string
}

var channelPlatformNames = map[string]string{
	"feishu":   "Feishu / Lark",
	"slack":    "Slack",
	"telegram": "Telegram",
	"wecom":    "WeCom",
	"dingtalk": "DingTalk",
}

var channelAccountEmailEn = channelAccountEmailCopy{
	lang:       "en",
	subject:    "A %s account was linked to your Multica account",
	title:      "%s account linked",
	intro:      "Messages this chat account sends to the bot now run as %s.",
	platform:   "Platform",
	account:    "Chat account",
	workspace:  "Workspace",
	time:       "Linked at",
	button:     "View linked chat accounts",
	notYou:     "Wasn't you?",
	notYouDo:   "Unlink the account in Settings under Profile, then contact <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>.",
	footer:     "You received this email because a chat account was linked to %s.",
	timeLayout: "January 2, 2006 at 15:04 UTC",
}

var channelAccountEmailZhHans = channelAccountEmailCopy{
	lang:       "zh-Hans",
	subject:    "你的 Multica 账号绑定了一个%s账号",
	title:      "已绑定%s账号",
	intro:      "这个聊天账号发给机器人的消息，现在会以 %s 的身份运行。",
	platform:   "平台",
	account:    "聊天账号",
	workspace:  "工作区",
	time:       "绑定时间",
	button:     "查看已绑定的聊天账号",
	notYou:     "不是你本人操作？",
	notYouDo:   "请在「设置 → 个人资料」中解除绑定，并联系 <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>。",
	footer:     "你收到这封邮件，是因为有聊天账号绑定到了 %s。",
	timeLayout: "2006年1月2日 15:04 (UTC)",
	platforms: map[string]string{
		"feishu": "飞书", "wecom": "企业微信", "dingtalk": "钉钉",
		"slack": " Slack ", "telegram": " Telegram ",
	},
}

var channelAccountEmailZhHant = channelAccountEmailCopy{
	lang:       "zh-Hant",
	subject:    "你的 Multica 帳號綁定了一個%s帳號",
	title:      "已綁定%s帳號",
	intro:      "這個聊天帳號傳給機器人的訊息，現在會以 %s 的身分執行。",
	platform:   "平台",
	account:    "聊天帳號",
	workspace:  "工作區",
	time:       "綁定時間",
	button:     "查看已綁定的聊天帳號",
	notYou:     "不是你本人操作？",
	notYouDo:   "請在「設定 → 個人資料」中解除綁定，並聯絡 <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>。",
	footer:     "你收到這封郵件，是因為有聊天帳號綁定到了 %s。",
	timeLayout: "2006年1月2日 15:04 (UTC)",
	platforms: map[string]string{
		"feishu": "飛書", "wecom": "企業微信", "dingtalk": "釘釘",
		"slack": " Slack ", "telegram": " Telegram ",
	},
}

// channelAccountEmailLocale picks the copy for a user's language preference.
// Locales without a translation here read English, like the other account
// emails.
func channelAccountEmailLocale(language string) channelAccountEmailCopy {
	switch language {
	case "zh-Hans":
		return channelAccountEmailZhHans
	case "zh-Hant":
		return channelAccountEmailZhHant
	default:
		return channelAccountEmailEn
	}
}

func (c channelAccountEmailCopy) platformName(channelType string) string {
	if name, ok := c.platforms[channelType]; ok {
		return name
	}
	if name, ok := channelPlatformNames[channelType]; ok {
		return name
	}
	return channelType
}

func buildChannelAccountLinkedEmail(msg ChannelAccountLinkedEmail) (subject, body string) {
	c := channelAccountEmailLocale(msg.Language)
	platform := c.platformName(msg.Platform)
	title := fmt.Sprintf(c.title, platform)
	account := msg.AccountID
	if msg.AccountName != "" {
		account = msg.AccountName + " (" + msg.AccountID + ")"
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 12px 0;font-size:22px;line-height:30px;font-weight:700;color:%s;">%s</td></tr>`,
		emailText, html.EscapeString(title))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 16px 0;font-size:15px;line-height:24px;color:%s;">%s</td></tr>`,
		emailMuted, html.EscapeString(fmt.Sprintf(c.intro, msg.To)))
	b.WriteString(`<tr><td style="padding:0 0 24px 0;"><table role="presentation" width="100%" cellspacing="0" cellpadding="0">`)
	for _, row := range [][2]string{
		{c.platform, strings.TrimSpace(platform)},
		{c.account, account},
		{c.workspace, msg.WorkspaceName},
		{c.time, msg.At.UTC().Format(c.timeLayout)},
	} {
		fmt.Fprintf(&b, `<tr><td width="120" valign="top" style="padding:4px 12px 4px 0;font-size:14px;line-height:22px;color:%s;">%s</td><td valign="top" style="padding:4px 0;font-size:14px;line-height:22px;color:%s;word-break:break-word;">%s</td></tr>`,
			emailSubtle, html.EscapeString(row[0]), emailText, html.EscapeString(row[1]))
	}
	b.WriteString(`</table></td></tr>`)
	if msg.SettingsURL != "" {
		fmt.Fprintf(&b, `<tr><td style="padding:0 0 24px 0;"><a href="%s" style="display:inline-block;padding:10px 18px;border-radius:8px;background:%s;color:#ffffff;font-size:14px;line-height:20px;font-weight:600;text-decoration:none;">%s</a></td></tr>`,
			html.EscapeString(msg.SettingsURL), emailText, html.EscapeString(c.button))
	}
	writeTwoFactorNotYou(&b, c.notYou, fmt.Sprintf(c.notYouDo, accountSupportEmail))

	footer := html.EscapeString(fmt.Sprintf(c.footer, msg.To))
	return fmt.Sprintf(c.subject, platform), accountEmailLayout(c.lang, title, b.String(), footer)
}
