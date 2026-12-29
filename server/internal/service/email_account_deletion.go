package service

import (
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/publiclinks"
	"github.com/resend/resend-go/v2"
)

// Account deletion emails (MUL-10578). Deleting an account cannot be undone,
// so the confirmation code email spells out what the code will do before it
// shows the code, and the second email confirms the deletion to the address
// that just lost its account.

// OutboundEmail is one rendered message. Code is set for code emails only, so
// tests can read the code without parsing HTML.
type OutboundEmail struct {
	To      string
	Subject string
	HTML    string
	Code    string
}

// AccountDeletionCodeEmail is the input of SendAccountDeletionCode.
type AccountDeletionCodeEmail struct {
	To       string
	Code     string
	Language string
	// ExpiresIn is how long the code stays valid.
	ExpiresIn time.Duration
	// SoleMemberWorkspaces are the workspaces deleted together with the
	// account because nobody else is in them.
	SoleMemberWorkspaces []string
}

// AccountDeletedEmail is the input of SendAccountDeletedEmail.
type AccountDeletedEmail struct {
	To                string
	Language          string
	DeletedAt         time.Time
	DeletedWorkspaces []string
}

// SetAccountEmailSender installs an optional override for the account
// deletion emails, for tests. Passing nil clears it.
func (s *EmailService) SetAccountEmailSender(fn func(OutboundEmail) error) {
	s.codeSenderMu.Lock()
	s.accountSender = fn
	s.codeSenderMu.Unlock()
}

// SendAccountDeletionCode sends the code that confirms an account deletion.
// Like the sign-in code, it is printed to stdout only when no email backend
// is configured.
func (s *EmailService) SendAccountDeletionCode(msg AccountDeletionCodeEmail) error {
	subject, body := buildAccountDeletionCodeEmail(msg)
	return s.deliverAccountEmail(OutboundEmail{To: msg.To, Subject: subject, HTML: body, Code: msg.Code},
		fmt.Sprintf("[DEV] Account deletion code for %s: %s", msg.To, msg.Code))
}

// SendAccountDeletedEmail confirms a completed deletion to the address the
// account used.
func (s *EmailService) SendAccountDeletedEmail(msg AccountDeletedEmail) error {
	subject, body := buildAccountDeletedEmail(msg)
	return s.deliverAccountEmail(OutboundEmail{To: msg.To, Subject: subject, HTML: body},
		fmt.Sprintf("[DEV] Account deleted email to %s", msg.To))
}

func (s *EmailService) deliverAccountEmail(msg OutboundEmail, devLine string) error {
	s.codeSenderMu.RLock()
	sender := s.accountSender
	s.codeSenderMu.RUnlock()
	if sender != nil {
		return sender(msg)
	}
	if s.smtpHost != "" {
		return s.sendSMTP(msg.To, msg.Subject, msg.HTML)
	}
	if s.client == nil {
		fmt.Println(devLine)
		return nil
	}
	_, err := s.client.Emails.Send(&resend.SendEmailRequest{
		From:    s.fromEmail,
		To:      []string{msg.To},
		Subject: msg.Subject,
		Html:    msg.HTML,
	})
	return err
}

// accountEmailLocale picks the copy for a user's language preference. Locales
// without a translation here read English.
func accountEmailLocale(language string) accountEmailCopy {
	switch language {
	case "zh-Hans":
		return accountEmailZhHans
	case "zh-Hant":
		return accountEmailZhHant
	default:
		return accountEmailEn
	}
}

type accountEmailCopy struct {
	lang string

	codeSubject   string
	codePreheader string
	codeBadge     string
	codeTitle     string
	codeIntro     string // %s: email
	codeHint      string // %d: minutes
	codeWillTitle string
	codeWill      []accountEmailPoint
	// %d: count; the list of names follows. The One form is used for a
	// single workspace and may be empty when the language has no plural.
	codeWorkspacesTitle    string
	codeWorkspacesTitleOne string
	codeWorkspacesBody     string
	codeRejoin             string // %s: email
	codeNotYouTitle        string
	codeNotYouBody         string // %s: support email
	codeFooter             string // %s: email

	doneSubject      string
	donePreheader    string
	doneTitle        string
	doneIntro        string // %s: email, %s: time
	doneDeletedTitle string
	doneDeleted      []string
	doneWorkspaces   string
	doneKeptTitle    string
	doneKept         string
	doneRejoin       string // %s: email
	doneNotYouTitle  string
	doneNotYouBody   string // %s: support email
	doneFooter       string
	timeLayout       string

	andMore string // %d: count
}

type accountEmailPoint struct {
	Lead string
	Body string
}

// accountSupportEmail is the contact address in account emails (deletion and
// two-step verification): MULTICA_SUPPORT_EMAIL when configured, otherwise
// the upstream address.
func accountSupportEmail() string { return publiclinks.SupportEmail() }

// maxListedWorkspaces caps the workspace names an email lists; the rest are
// summarized as a count.
const maxListedWorkspaces = 10

// maxWorkspaceNameRunes caps each listed name so a long name cannot push the
// warning out of view.
const maxWorkspaceNameRunes = 60

var accountEmailEn = accountEmailCopy{
	lang:          "en",
	codeSubject:   "Confirm permanent deletion of your Multica account",
	codePreheader: "Only enter this code if you want to delete your account. This can't be undone.",
	codeBadge:     "Permanent action",
	codeTitle:     "You're about to permanently delete your Multica account",
	codeIntro:     "We received a request to delete the Multica account <strong>%s</strong>. To confirm, enter this code in Multica:",
	codeHint:      "This code expires in %d minutes. Only use it if you're sure.",
	codeWillTitle: "Deleting your account will:",
	codeWill: []accountEmailPoint{
		{Lead: "Take effect immediately and can't be undone.", Body: "There is no grace period. Multica support can't restore your account or anything deleted with it."},
		{Lead: "Sign you out everywhere and revoke your access.", Body: "Every session ends, and your personal access tokens, CLI sign-ins and the runtimes connected with your account stop working."},
		{Lead: "Delete your private data.", Body: "Your private chats with agents, your connected apps and personal integrations, your settings and your profile are deleted."},
		{Lead: "Remove you from your other workspaces.", Body: "Issues, comments and docs you wrote there stay, but no longer show your name as the author."},
	},
	codeWorkspacesTitle:    "%d workspaces will be deleted with your account.",
	codeWorkspacesTitleOne: "1 workspace will be deleted with your account.",
	codeWorkspacesBody:     "You're the only member, so everything in them is deleted too: issues, docs, agents, autopilots and files.",
	codeRejoin:             "Signing up again with %s later creates a new, empty account. None of your current data comes back.",
	codeNotYouTitle:        "Didn't ask to delete your account?",
	codeNotYouBody:         "Don't enter or share this code. Your account stays as it is unless this code is entered. The request came from a device signed in to your account, so sign out of devices you don't recognize and contact <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>.",
	codeFooter:             "Multica will never ask you for this code. You received this email because account deletion was requested for %s.",

	doneSubject:      "Your Multica account has been deleted",
	donePreheader:    "Your account and personal data have been deleted.",
	doneTitle:        "Your Multica account has been deleted",
	doneIntro:        "The Multica account <strong>%s</strong> was permanently deleted on %s.",
	doneDeletedTitle: "What was deleted",
	doneDeleted: []string{
		"Your profile, sign-in methods, sessions and access tokens",
		"Your private chats, connected apps and personal integrations",
	},
	doneWorkspaces:  "Workspaces where you were the only member:",
	doneKeptTitle:   "What stays",
	doneKept:        "Issues, comments and docs you wrote in shared workspaces stay with those workspaces, but no longer show your name as the author.",
	doneRejoin:      "You're welcome back any time: signing up with %s creates a new, empty account.",
	doneNotYouTitle: "Didn't delete your account?",
	doneNotYouBody:  "Contact <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a> right away.",
	doneFooter:      "This is the last email you'll receive about this account.",
	timeLayout:      "January 2, 2006 at 15:04 UTC",

	andMore: "and %d more",
}

var accountEmailZhHans = accountEmailCopy{
	lang:          "zh-Hans",
	codeSubject:   "确认永久删除你的 Multica 账号",
	codePreheader: "只有在你确定要删除账号时才输入这个验证码。删除后无法恢复。",
	codeBadge:     "永久操作",
	codeTitle:     "你正在永久删除你的 Multica 账号",
	codeIntro:     "我们收到了删除 Multica 账号 <strong>%s</strong> 的请求。如确认删除，请在 Multica 中输入以下验证码：",
	codeHint:      "验证码 %d 分钟内有效。请确认无误后再使用。",
	codeWillTitle: "删除账号后：",
	codeWill: []accountEmailPoint{
		{Lead: "立即生效，无法撤销。", Body: "没有冷静期，Multica 客服也无法恢复你的账号或随账号删除的任何数据。"},
		{Lead: "所有设备退出登录，访问权限全部失效。", Body: "所有会话结束，你的个人访问令牌、CLI 登录和用你的账号连接的运行时都会停止工作。"},
		{Lead: "删除你的个人数据。", Body: "你和智能体的私人对话、已连接的应用和个人授权、个人设置和个人资料都会被删除。"},
		{Lead: "退出你所在的其他工作区。", Body: "你在其中写的任务、评论和文档会保留，但作者处不再显示你的名字。"},
	},
	codeWorkspacesTitle: "%d 个工作区会随账号一起删除。",
	codeWorkspacesBody:  "这些工作区只有你一个成员，里面的所有内容都会被删除：任务、文档、智能体、自动化和文件。",
	codeRejoin:          "之后用 %s 重新注册，会得到一个全新的空账号，现在的数据不会恢复。",
	codeNotYouTitle:     "不是你本人操作？",
	codeNotYouBody:      "请不要输入或把验证码告诉任何人。只要不输入这个验证码，你的账号就不会被删除。这个请求来自一台登录了你账号的设备，请退出你不认识的设备，并联系 <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>。",
	codeFooter:          "Multica 不会向你索要这个验证码。你收到这封邮件，是因为有人为 %s 申请了删除账号。",

	doneSubject:      "你的 Multica 账号已删除",
	donePreheader:    "你的账号和个人数据已删除。",
	doneTitle:        "你的 Multica 账号已删除",
	doneIntro:        "Multica 账号 <strong>%s</strong> 已于 %s 永久删除。",
	doneDeletedTitle: "已删除的内容",
	doneDeleted: []string{
		"你的个人资料、登录方式、会话和访问令牌",
		"你的私人对话、已连接的应用和个人授权",
	},
	doneWorkspaces:  "只有你一个成员的工作区：",
	doneKeptTitle:   "保留的内容",
	doneKept:        "你在共享工作区中写的任务、评论和文档会留在这些工作区中，但作者处不再显示你的名字。",
	doneRejoin:      "欢迎随时回来：用 %s 注册会得到一个全新的空账号。",
	doneNotYouTitle: "不是你本人删除的？",
	doneNotYouBody:  "请立即联系 <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>。",
	doneFooter:      "这是你会收到的关于这个账号的最后一封邮件。",
	timeLayout:      "2006年1月2日 15:04 (UTC)",

	andMore: "以及另外 %d 个",
}

var accountEmailZhHant = accountEmailCopy{
	lang:          "zh-Hant",
	codeSubject:   "確認永久刪除你的 Multica 帳號",
	codePreheader: "只有在你確定要刪除帳號時才輸入這個驗證碼。刪除後無法復原。",
	codeBadge:     "永久操作",
	codeTitle:     "你正在永久刪除你的 Multica 帳號",
	codeIntro:     "我們收到了刪除 Multica 帳號 <strong>%s</strong> 的請求。如確認刪除，請在 Multica 中輸入以下驗證碼：",
	codeHint:      "驗證碼 %d 分鐘內有效。請確認無誤後再使用。",
	codeWillTitle: "刪除帳號後：",
	codeWill: []accountEmailPoint{
		{Lead: "立即生效，無法撤銷。", Body: "沒有冷靜期，Multica 客服也無法復原你的帳號或隨帳號刪除的任何資料。"},
		{Lead: "所有裝置退出登入，存取權限全部失效。", Body: "所有工作階段結束，你的個人存取權杖、CLI 登入和用你的帳號連線的執行環境都會停止運作。"},
		{Lead: "刪除你的個人資料。", Body: "你和 AI 代理的私人對話、已連線的應用程式和個人授權、個人設定和個人檔案都會被刪除。"},
		{Lead: "退出你所在的其他工作區。", Body: "你在其中撰寫的任務、評論和文件會保留，但作者處不再顯示你的名字。"},
	},
	codeWorkspacesTitle: "%d 個工作區會隨帳號一起刪除。",
	codeWorkspacesBody:  "這些工作區只有你一個成員，裡面的所有內容都會被刪除：任務、文件、AI 代理、自動化和檔案。",
	codeRejoin:          "之後用 %s 重新註冊，會得到一個全新的空帳號，現在的資料不會復原。",
	codeNotYouTitle:     "不是你本人操作？",
	codeNotYouBody:      "請不要輸入或把驗證碼告訴任何人。只要不輸入這個驗證碼，你的帳號就不會被刪除。這個請求來自一台登入了你帳號的裝置，請在你不認識的裝置上退出登入，並聯絡 <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>。",
	codeFooter:          "Multica 不會向你索取這個驗證碼。你收到這封郵件，是因為有人為 %s 申請了刪除帳號。",

	doneSubject:      "你的 Multica 帳號已刪除",
	donePreheader:    "你的帳號和個人資料已刪除。",
	doneTitle:        "你的 Multica 帳號已刪除",
	doneIntro:        "Multica 帳號 <strong>%s</strong> 已於 %s 永久刪除。",
	doneDeletedTitle: "已刪除的內容",
	doneDeleted: []string{
		"你的個人檔案、登入方式、工作階段和存取權杖",
		"你的私人對話、已連線的應用程式和個人授權",
	},
	doneWorkspaces:  "只有你一個成員的工作區：",
	doneKeptTitle:   "保留的內容",
	doneKept:        "你在共用工作區中撰寫的任務、評論和文件會留在這些工作區中，但作者處不再顯示你的名字。",
	doneRejoin:      "歡迎隨時回來：用 %s 註冊會得到一個全新的空帳號。",
	doneNotYouTitle: "不是你本人刪除的？",
	doneNotYouBody:  "請立即聯絡 <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>。",
	doneFooter:      "這是你會收到關於這個帳號的最後一封郵件。",
	timeLayout:      "2006年1月2日 15:04 (UTC)",

	andMore: "以及另外 %d 個",
}

// Palette. Email clients ignore stylesheets, so every style is inline.
const (
	emailFontStack  = `-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', Helvetica, Arial, sans-serif`
	emailText       = "#18181b"
	emailMuted      = "#52525b"
	emailSubtle     = "#71717a"
	emailBorder     = "#e4e4e7"
	emailCanvas     = "#f4f4f5"
	emailDanger     = "#b91c1c"
	emailDangerSoft = "#fef2f2"
	emailDangerLine = "#fecaca"
)

func buildAccountDeletionCodeEmail(msg AccountDeletionCodeEmail) (subject, body string) {
	c := accountEmailLocale(msg.Language)
	email := html.EscapeString(msg.To)
	minutes := int(msg.ExpiresIn.Round(time.Minute) / time.Minute)
	if minutes < 1 {
		minutes = 10
	}

	var b strings.Builder
	// Badge + title.
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 12px 0;"><span style="display:inline-block;padding:4px 10px;border-radius:999px;background:%s;border:1px solid %s;color:%s;font-size:12px;font-weight:600;letter-spacing:0.02em;">%s</span></td></tr>`,
		emailDangerSoft, emailDangerLine, emailDanger, html.EscapeString(c.codeBadge))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 12px 0;font-size:22px;line-height:30px;font-weight:700;color:%s;">%s</td></tr>`,
		emailText, html.EscapeString(c.codeTitle))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 20px 0;font-size:15px;line-height:24px;color:%s;">%s</td></tr>`,
		emailMuted, fmt.Sprintf(c.codeIntro, email))

	// Code.
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 8px 0;"><table role="presentation" width="100%%" cellspacing="0" cellpadding="0" style="border-collapse:separate;"><tr><td align="center" style="padding:20px 12px;border:2px dashed %s;border-radius:12px;background:%s;font-family:'SFMono-Regular', Menlo, Consolas, monospace;font-size:34px;line-height:40px;font-weight:700;letter-spacing:10px;color:%s;">%s</td></tr></table></td></tr>`,
		emailDangerLine, emailDangerSoft, emailText, html.EscapeString(msg.Code))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 28px 0;font-size:13px;line-height:20px;color:%s;text-align:center;">%s</td></tr>`,
		emailSubtle, html.EscapeString(fmt.Sprintf(c.codeHint, minutes)))

	// Consequences.
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 12px 0;font-size:16px;line-height:24px;font-weight:700;color:%s;">%s</td></tr>`,
		emailText, html.EscapeString(c.codeWillTitle))
	b.WriteString(`<tr><td style="padding:0 0 8px 0;"><table role="presentation" width="100%" cellspacing="0" cellpadding="0">`)
	n := 0
	for i, p := range c.codeWill {
		n++
		writeAccountEmailPoint(&b, n, p.Lead, html.EscapeString(p.Body))
		if i == 0 && len(msg.SoleMemberWorkspaces) > 0 {
			// The irreversible loss of whole workspaces is the second thing
			// a reader sees, right after "can't be undone".
			n++
			title := fmt.Sprintf(c.codeWorkspacesTitle, len(msg.SoleMemberWorkspaces))
			if len(msg.SoleMemberWorkspaces) == 1 && c.codeWorkspacesTitleOne != "" {
				title = c.codeWorkspacesTitleOne
			}
			writeAccountEmailPoint(&b, n, title,
				html.EscapeString(c.codeWorkspacesBody)+workspaceListHTML(c, msg.SoleMemberWorkspaces))
		}
	}
	b.WriteString(`</table></td></tr>`)
	fmt.Fprintf(&b, `<tr><td style="padding:4px 0 24px 0;font-size:14px;line-height:22px;color:%s;">%s</td></tr>`,
		emailMuted, html.EscapeString(fmt.Sprintf(c.codeRejoin, msg.To)))

	// Not you.
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 8px 0;"><table role="presentation" width="100%%" cellspacing="0" cellpadding="0"><tr><td style="padding:16px 18px;border-radius:10px;background:%s;border:1px solid %s;"><div style="font-size:14px;line-height:22px;font-weight:700;color:%s;padding-bottom:4px;">%s</div><div style="font-size:14px;line-height:22px;color:%s;">%s</div></td></tr></table></td></tr>`,
		emailDangerSoft, emailDangerLine, emailDanger, html.EscapeString(c.codeNotYouTitle), emailText, fmt.Sprintf(c.codeNotYouBody, accountSupportEmail()))

	footer := html.EscapeString(fmt.Sprintf(c.codeFooter, msg.To))
	return c.codeSubject, accountEmailLayout(c.lang, c.codePreheader, b.String(), footer)
}

func buildAccountDeletedEmail(msg AccountDeletedEmail) (subject, body string) {
	c := accountEmailLocale(msg.Language)
	email := html.EscapeString(msg.To)
	deletedAt := msg.DeletedAt
	if deletedAt.IsZero() {
		deletedAt = time.Now()
	}
	when := html.EscapeString(deletedAt.UTC().Format(c.timeLayout))

	var b strings.Builder
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 12px 0;font-size:22px;line-height:30px;font-weight:700;color:%s;">%s</td></tr>`,
		emailText, html.EscapeString(c.doneTitle))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 24px 0;font-size:15px;line-height:24px;color:%s;">%s</td></tr>`,
		emailMuted, fmt.Sprintf(c.doneIntro, email, when))

	fmt.Fprintf(&b, `<tr><td style="padding:0 0 8px 0;font-size:16px;line-height:24px;font-weight:700;color:%s;">%s</td></tr>`,
		emailText, html.EscapeString(c.doneDeletedTitle))
	b.WriteString(`<tr><td style="padding:0 0 20px 0;font-size:14px;line-height:22px;">`)
	b.WriteString(`<ul style="margin:0;padding:0 0 0 20px;color:` + emailMuted + `;">`)
	for _, item := range c.doneDeleted {
		fmt.Fprintf(&b, `<li style="margin:0 0 4px 0;">%s</li>`, html.EscapeString(item))
	}
	if len(msg.DeletedWorkspaces) > 0 {
		fmt.Fprintf(&b, `<li style="margin:0 0 4px 0;">%s%s</li>`, html.EscapeString(c.doneWorkspaces), workspaceListHTML(c, msg.DeletedWorkspaces))
	}
	b.WriteString(`</ul></td></tr>`)

	fmt.Fprintf(&b, `<tr><td style="padding:0 0 8px 0;font-size:16px;line-height:24px;font-weight:700;color:%s;">%s</td></tr>`,
		emailText, html.EscapeString(c.doneKeptTitle))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 20px 0;font-size:14px;line-height:22px;color:%s;">%s</td></tr>`,
		emailMuted, html.EscapeString(c.doneKept))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 24px 0;font-size:14px;line-height:22px;color:%s;">%s</td></tr>`,
		emailMuted, html.EscapeString(fmt.Sprintf(c.doneRejoin, msg.To)))

	fmt.Fprintf(&b, `<tr><td style="padding:0 0 8px 0;"><table role="presentation" width="100%%" cellspacing="0" cellpadding="0"><tr><td style="padding:16px 18px;border-radius:10px;background:%s;border:1px solid %s;"><div style="font-size:14px;line-height:22px;font-weight:700;color:%s;padding-bottom:4px;">%s</div><div style="font-size:14px;line-height:22px;color:%s;">%s</div></td></tr></table></td></tr>`,
		emailDangerSoft, emailDangerLine, emailDanger, html.EscapeString(c.doneNotYouTitle), emailText, fmt.Sprintf(c.doneNotYouBody, accountSupportEmail()))

	return c.doneSubject, accountEmailLayout(c.lang, c.donePreheader, b.String(), html.EscapeString(c.doneFooter))
}

// writeAccountEmailPoint renders one numbered consequence. bodyHTML must
// already be escaped.
func writeAccountEmailPoint(b *strings.Builder, n int, lead, bodyHTML string) {
	fmt.Fprintf(b, `<tr><td valign="top" width="28" style="padding:2px 0 14px 0;"><div style="width:22px;height:22px;border-radius:999px;background:%s;color:%s;font-size:12px;line-height:22px;font-weight:700;text-align:center;">%d</div></td><td valign="top" style="padding:0 0 14px 8px;font-size:14px;line-height:22px;color:%s;"><strong style="color:%s;">%s</strong> %s</td></tr>`,
		emailDangerSoft, emailDanger, n, emailMuted, emailText, html.EscapeString(lead), bodyHTML)
}

// workspaceListHTML lists workspace names, escaped and capped.
func workspaceListHTML(c accountEmailCopy, names []string) string {
	var b strings.Builder
	b.WriteString(`<ul style="margin:8px 0 0 0;padding:0 0 0 18px;color:` + emailText + `;">`)
	for i, name := range names {
		if i == maxListedWorkspaces {
			fmt.Fprintf(&b, `<li style="margin:0 0 2px 0;color:%s;">%s</li>`, emailSubtle, html.EscapeString(fmt.Sprintf(c.andMore, len(names)-maxListedWorkspaces)))
			break
		}
		fmt.Fprintf(&b, `<li style="margin:0 0 2px 0;font-weight:600;">%s</li>`, html.EscapeString(truncateRunes(sanitizeSubjectField(name), maxWorkspaceNameRunes-1)))
	}
	b.WriteString(`</ul>`)
	return b.String()
}

// accountEmailLayout wraps rows in the shared frame: a hidden preheader for
// the inbox preview, the wordmark, a white card and a footer.
func accountEmailLayout(lang, preheader, rows, footerHTML string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<!DOCTYPE html><html lang="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="color-scheme" content="light"><title>Multica</title></head>`, lang)
	fmt.Fprintf(&b, `<body style="margin:0;padding:0;background:%s;font-family:%s;-webkit-font-smoothing:antialiased;">`, emailCanvas, emailFontStack)
	fmt.Fprintf(&b, `<div style="display:none;max-height:0;overflow:hidden;opacity:0;color:transparent;">%s</div>`, html.EscapeString(preheader))
	fmt.Fprintf(&b, `<table role="presentation" width="100%%" cellspacing="0" cellpadding="0" style="background:%s;"><tr><td align="center" style="padding:32px 16px;">`, emailCanvas)
	b.WriteString(`<table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="max-width:560px;">`)
	fmt.Fprintf(&b, `<tr><td style="padding:0 4px 16px 4px;font-size:18px;line-height:24px;font-weight:800;letter-spacing:-0.01em;color:%s;">Multica</td></tr>`, emailText)
	fmt.Fprintf(&b, `<tr><td style="background:#ffffff;border:1px solid %s;border-radius:14px;padding:32px 32px 24px 32px;"><table role="presentation" width="100%%" cellspacing="0" cellpadding="0">%s</table></td></tr>`, emailBorder, rows)
	fmt.Fprintf(&b, `<tr><td style="padding:16px 4px 0 4px;font-size:12px;line-height:18px;color:%s;">%s</td></tr>`, emailSubtle, footerHTML)
	b.WriteString(`</table></td></tr></table></body></html>`)
	return b.String()
}
