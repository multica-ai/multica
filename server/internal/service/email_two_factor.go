package service

import (
	"fmt"
	"html"
	"strings"
	"time"
)

// Two-step verification emails (MUL-11964): the code that confirms the
// account email before two-step verification is turned on, and a notice for
// every change to it afterwards. The notices are how the owner finds out when
// someone else changed their sign-in protection, so each one says what
// happened and what to do if it was not them.

// TwoFactorEvent names what a notice reports.
type TwoFactorEvent string

const (
	TwoFactorEnabled              TwoFactorEvent = "enabled"
	TwoFactorDisabled             TwoFactorEvent = "disabled"
	TwoFactorRecoveryCodesRenewed TwoFactorEvent = "recovery_codes_renewed"
	TwoFactorRecoveryCodeUsed     TwoFactorEvent = "recovery_code_used"
	// The four below report a method added to, or removed from, an account
	// that keeps two-step verification on.
	TwoFactorPasskeyAdded         TwoFactorEvent = "passkey_added"
	TwoFactorPasskeyRemoved       TwoFactorEvent = "passkey_removed"
	TwoFactorAuthenticatorAdded   TwoFactorEvent = "authenticator_added"
	TwoFactorAuthenticatorRemoved TwoFactorEvent = "authenticator_removed"
	// Runs on one of the account's machines no longer ask for a second step.
	TwoFactorRunsDisabled TwoFactorEvent = "runs_disabled"
)

// TwoFactorCodeEmail is the input of SendTwoFactorSetupCode.
type TwoFactorCodeEmail struct {
	To       string
	Code     string
	Language string
	// ExpiresIn is how long the code stays valid.
	ExpiresIn time.Duration
}

// TwoFactorNoticeEmail is the input of SendTwoFactorNotice.
type TwoFactorNoticeEmail struct {
	To       string
	Language string
	Event    TwoFactorEvent
	At       time.Time
	// RecoveryCodesLeft is shown for TwoFactorRecoveryCodeUsed. Negative when
	// it is not known: the notice then says nothing about how many are left.
	RecoveryCodesLeft int
}

// SendTwoFactorSetupCode sends the code that confirms the account email
// before two-step verification is turned on. Like the sign-in code, it is
// printed to stdout only when no email backend is configured.
func (s *EmailService) SendTwoFactorSetupCode(msg TwoFactorCodeEmail) error {
	subject, body := buildTwoFactorSetupCodeEmail(msg)
	return s.deliverAccountEmail(OutboundEmail{To: msg.To, Subject: subject, HTML: body, Code: msg.Code},
		fmt.Sprintf("[DEV] Two-step verification setup code for %s: %s", msg.To, msg.Code))
}

// SendTwoFactorNotice tells the account owner that their two-step
// verification changed or that a recovery code was used.
func (s *EmailService) SendTwoFactorNotice(msg TwoFactorNoticeEmail) error {
	subject, body := buildTwoFactorNoticeEmail(msg)
	return s.deliverAccountEmail(OutboundEmail{To: msg.To, Subject: subject, HTML: body},
		fmt.Sprintf("[DEV] Two-step verification notice (%s) to %s", msg.Event, msg.To))
}

type twoFactorNoticeCopy struct {
	subject string
	title   string
	body    string // %s: email
}

type twoFactorEmailCopy struct {
	lang string

	codeSubject     string
	codePreheader   string
	codeTitle       string
	codeIntro       string // %s: email
	codeHint        string // %d: minutes
	codeNotYouTitle string
	codeNotYouBody  string // %s: support email
	codeFooter      string

	notices map[TwoFactorEvent]twoFactorNoticeCopy
	// %d: codes left. The One form is used for exactly one and may be empty
	// when the language has no plural.
	codesLeft      string
	codesLeftOne   string
	codesLeftNone  string
	when           string // %s: time
	noticeNotYou   string
	noticeNotYouDo string // %s: support email
	noticeFooter   string // %s: email
	timeLayout     string
}

// twoFactorEmailLocale picks the copy for a user's language preference.
// Locales without a translation here read English, like the other account
// emails.
func twoFactorEmailLocale(language string) twoFactorEmailCopy {
	switch language {
	case "zh-Hans":
		return twoFactorEmailZhHans
	case "zh-Hant":
		return twoFactorEmailZhHant
	default:
		return twoFactorEmailEn
	}
}

var twoFactorEmailEn = twoFactorEmailCopy{
	lang:            "en",
	codeSubject:     "Your code to turn on two-step verification",
	codePreheader:   "Enter this code in Multica to keep setting up two-step verification.",
	codeTitle:       "Turn on two-step verification",
	codeIntro:       "Enter this code in Multica to keep setting up two-step verification for <strong>%s</strong>:",
	codeHint:        "This code expires in %d minutes.",
	codeNotYouTitle: "Didn't ask for this?",
	codeNotYouBody:  "Don't enter or share this code. The request came from a device signed in to your account, so sign out of devices you don't recognize and contact <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>.",
	codeFooter:      "Multica will never ask you for this code.",

	notices: map[TwoFactorEvent]twoFactorNoticeCopy{
		TwoFactorEnabled: {
			subject: "Two-step verification is on for your Multica account",
			title:   "Two-step verification is on",
			body:    "Signing in to %s now asks for a second step after your email code or Google sign-in: your passkey or a code from your authenticator app. Keep your recovery codes somewhere safe: they are how you get back in when you cannot do that step.",
		},
		TwoFactorDisabled: {
			subject: "Two-step verification was turned off for your Multica account",
			title:   "Two-step verification was turned off",
			body:    "Signing in to %s no longer asks for a second step. The passkeys, authenticator app and recovery codes for this account no longer work.",
		},
		TwoFactorRecoveryCodesRenewed: {
			subject: "Your Multica recovery codes were replaced",
			title:   "Your recovery codes were replaced",
			body:    "A new set of recovery codes was generated for %s. The previous codes no longer work.",
		},
		TwoFactorRecoveryCodeUsed: {
			subject: "A recovery code was used on your Multica account",
			title:   "A recovery code was used",
			body:    "A recovery code for %s was used, to sign in or to confirm a change to two-step verification. Each recovery code works once.",
		},
		TwoFactorPasskeyAdded: {
			subject: "A passkey was added to your Multica account",
			title:   "A passkey was added",
			body:    "A new passkey can now be used as the second step when signing in to %s.",
		},
		TwoFactorPasskeyRemoved: {
			subject: "A passkey was removed from your Multica account",
			title:   "A passkey was removed",
			body:    "One of the passkeys for %s was removed. It can no longer be used to sign in.",
		},
		TwoFactorAuthenticatorAdded: {
			subject: "An authenticator app was added to your Multica account",
			title:   "An authenticator app was added",
			body:    "Codes from an authenticator app can now be used as the second step when signing in to %s.",
		},
		TwoFactorAuthenticatorRemoved: {
			subject: "The authenticator app was removed from your Multica account",
			title:   "The authenticator app was removed",
			body:    "Codes from the authenticator app for %s no longer work.",
		},
		TwoFactorRunsDisabled: {
			subject: "Two-step verification for runs was turned off on a machine",
			title:   "Two-step verification for runs was turned off",
			body:    "Agents can now run on one of the machines of %s without two-step verification.",
		},
	},
	codesLeft:      "You have %d recovery codes left.",
	codesLeftOne:   "You have 1 recovery code left. Generate a new set in Settings.",
	codesLeftNone:  "You have no recovery codes left. Generate a new set in Settings.",
	when:           "This happened on %s.",
	noticeNotYou:   "Wasn't you?",
	noticeNotYouDo: "Someone else may have access to your account. Sign out of devices you don't recognize and contact <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a> right away.",
	noticeFooter:   "You received this email because the sign-in settings of %s changed.",
	timeLayout:     "January 2, 2006 at 15:04 UTC",
}

var twoFactorEmailZhHans = twoFactorEmailCopy{
	lang:            "zh-Hans",
	codeSubject:     "开启两步验证的验证码",
	codePreheader:   "在 Multica 中输入这个验证码，继续设置两步验证。",
	codeTitle:       "开启两步验证",
	codeIntro:       "在 Multica 中输入以下验证码，继续为 <strong>%s</strong> 设置两步验证：",
	codeHint:        "验证码 %d 分钟内有效。",
	codeNotYouTitle: "不是你本人操作？",
	codeNotYouBody:  "请不要输入或把验证码告诉任何人。这个请求来自一台登录了你账号的设备，请退出你不认识的设备，并联系 <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>。",
	codeFooter:      "Multica 不会向你索要这个验证码。",

	notices: map[TwoFactorEvent]twoFactorNoticeCopy{
		TwoFactorEnabled: {
			subject: "你的 Multica 账号已开启两步验证",
			title:   "两步验证已开启",
			body:    "之后登录 %s 时，在邮箱验证码或 Google 登录之后，还需要完成第二步：使用通行密钥，或输入身份验证器应用里的验证码。请妥善保存恢复码：无法完成第二步时，只有恢复码能让你重新登录。",
		},
		TwoFactorDisabled: {
			subject: "你的 Multica 账号已关闭两步验证",
			title:   "两步验证已关闭",
			body:    "之后登录 %s 不再需要第二步。这个账号的通行密钥、身份验证器应用和恢复码已失效。",
		},
		TwoFactorRecoveryCodesRenewed: {
			subject: "你的 Multica 恢复码已更换",
			title:   "恢复码已更换",
			body:    "已为 %s 生成一组新的恢复码，之前的恢复码已失效。",
		},
		TwoFactorRecoveryCodeUsed: {
			subject: "你的 Multica 账号使用了一个恢复码",
			title:   "有一个恢复码被使用",
			body:    "%s 的一个恢复码已被使用，用于登录或确认对两步验证的更改。每个恢复码只能使用一次。",
		},
		TwoFactorPasskeyAdded: {
			subject: "你的 Multica 账号添加了一个通行密钥",
			title:   "已添加通行密钥",
			body:    "登录 %s 时，现在可以用新的通行密钥完成第二步。",
		},
		TwoFactorPasskeyRemoved: {
			subject: "你的 Multica 账号移除了一个通行密钥",
			title:   "已移除通行密钥",
			body:    "%s 的一个通行密钥已被移除，不能再用它登录。",
		},
		TwoFactorAuthenticatorAdded: {
			subject: "你的 Multica 账号添加了身份验证器应用",
			title:   "已添加身份验证器应用",
			body:    "登录 %s 时，现在可以用身份验证器应用里的验证码完成第二步。",
		},
		TwoFactorAuthenticatorRemoved: {
			subject: "你的 Multica 账号移除了身份验证器应用",
			title:   "已移除身份验证器应用",
			body:    "%s 的身份验证器应用验证码已失效。",
		},
		TwoFactorRunsDisabled: {
			subject: "你的一台机器已关闭运行前的两步验证",
			title:   "运行前的两步验证已关闭",
			body:    "Agent 现在可以在 %s 的一台机器上直接运行，不再需要两步验证。",
		},
	},
	codesLeft:      "你还剩 %d 个恢复码。",
	codesLeftNone:  "你的恢复码已用完，请在设置中重新生成。",
	when:           "操作时间：%s。",
	noticeNotYou:   "不是你本人操作？",
	noticeNotYouDo: "可能有其他人能访问你的账号。请退出你不认识的设备，并立即联系 <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>。",
	noticeFooter:   "你收到这封邮件，是因为 %s 的登录设置发生了变化。",
	timeLayout:     "2006年1月2日 15:04 (UTC)",
}

var twoFactorEmailZhHant = twoFactorEmailCopy{
	lang:            "zh-Hant",
	codeSubject:     "開啟兩步驟驗證的驗證碼",
	codePreheader:   "在 Multica 中輸入這個驗證碼，繼續設定兩步驟驗證。",
	codeTitle:       "開啟兩步驟驗證",
	codeIntro:       "在 Multica 中輸入以下驗證碼，繼續為 <strong>%s</strong> 設定兩步驟驗證：",
	codeHint:        "驗證碼 %d 分鐘內有效。",
	codeNotYouTitle: "不是你本人操作？",
	codeNotYouBody:  "請不要輸入或把驗證碼告訴任何人。這個請求來自一台登入了你帳號的裝置，請登出你不認識的裝置，並聯絡 <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>。",
	codeFooter:      "Multica 不會向你索取這個驗證碼。",

	notices: map[TwoFactorEvent]twoFactorNoticeCopy{
		TwoFactorEnabled: {
			subject: "你的 Multica 帳號已開啟兩步驟驗證",
			title:   "兩步驟驗證已開啟",
			body:    "之後登入 %s 時，在信箱驗證碼或 Google 登入之後，還需要完成第二步：使用通行密鑰，或輸入驗證器應用裡的驗證碼。請妥善保存復原碼：無法完成第二步時，只有復原碼能讓你重新登入。",
		},
		TwoFactorDisabled: {
			subject: "你的 Multica 帳號已關閉兩步驟驗證",
			title:   "兩步驟驗證已關閉",
			body:    "之後登入 %s 不再需要第二步。這個帳號的通行密鑰、驗證器應用和復原碼已失效。",
		},
		TwoFactorRecoveryCodesRenewed: {
			subject: "你的 Multica 復原碼已更換",
			title:   "復原碼已更換",
			body:    "已為 %s 產生一組新的復原碼，之前的復原碼已失效。",
		},
		TwoFactorRecoveryCodeUsed: {
			subject: "你的 Multica 帳號使用了一個復原碼",
			title:   "有一個復原碼被使用",
			body:    "%s 的一個復原碼已被使用，用於登入或確認對兩步驟驗證的變更。每個復原碼只能使用一次。",
		},
		TwoFactorPasskeyAdded: {
			subject: "你的 Multica 帳號新增了一個通行密鑰",
			title:   "已新增通行密鑰",
			body:    "登入 %s 時，現在可以用新的通行密鑰完成第二步。",
		},
		TwoFactorPasskeyRemoved: {
			subject: "你的 Multica 帳號移除了一個通行密鑰",
			title:   "已移除通行密鑰",
			body:    "%s 的一個通行密鑰已被移除，不能再用它登入。",
		},
		TwoFactorAuthenticatorAdded: {
			subject: "你的 Multica 帳號新增了驗證器應用",
			title:   "已新增驗證器應用",
			body:    "登入 %s 時，現在可以用驗證器應用裡的驗證碼完成第二步。",
		},
		TwoFactorAuthenticatorRemoved: {
			subject: "你的 Multica 帳號移除了驗證器應用",
			title:   "已移除驗證器應用",
			body:    "%s 的驗證器應用驗證碼已失效。",
		},
		TwoFactorRunsDisabled: {
			subject: "你的一台機器已關閉執行前的兩步驟驗證",
			title:   "執行前的兩步驟驗證已關閉",
			body:    "Agent 現在可以在 %s 的一台機器上直接執行，不再需要兩步驟驗證。",
		},
	},
	codesLeft:      "你還剩 %d 個復原碼。",
	codesLeftNone:  "你的復原碼已用完，請在設定中重新產生。",
	when:           "操作時間：%s。",
	noticeNotYou:   "不是你本人操作？",
	noticeNotYouDo: "可能有其他人能存取你的帳號。請登出你不認識的裝置，並立即聯絡 <a href=\"mailto:%[1]s\" style=\"color:#b91c1c;\">%[1]s</a>。",
	noticeFooter:   "你收到這封郵件，是因為 %s 的登入設定發生了變化。",
	timeLayout:     "2006年1月2日 15:04 (UTC)",
}

func buildTwoFactorSetupCodeEmail(msg TwoFactorCodeEmail) (subject, body string) {
	c := twoFactorEmailLocale(msg.Language)
	minutes := int(msg.ExpiresIn.Round(time.Minute) / time.Minute)
	if minutes < 1 {
		minutes = 10
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 12px 0;font-size:22px;line-height:30px;font-weight:700;color:%s;">%s</td></tr>`,
		emailText, html.EscapeString(c.codeTitle))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 20px 0;font-size:15px;line-height:24px;color:%s;">%s</td></tr>`,
		emailMuted, fmt.Sprintf(c.codeIntro, html.EscapeString(msg.To)))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 8px 0;"><table role="presentation" width="100%%" cellspacing="0" cellpadding="0" style="border-collapse:separate;"><tr><td align="center" style="padding:20px 12px;border:1px solid %s;border-radius:12px;background:%s;font-family:'SFMono-Regular', Menlo, Consolas, monospace;font-size:34px;line-height:40px;font-weight:700;letter-spacing:10px;color:%s;">%s</td></tr></table></td></tr>`,
		emailBorder, emailCanvas, emailText, html.EscapeString(msg.Code))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 28px 0;font-size:13px;line-height:20px;color:%s;text-align:center;">%s</td></tr>`,
		emailSubtle, html.EscapeString(fmt.Sprintf(c.codeHint, minutes)))
	writeTwoFactorNotYou(&b, c.codeNotYouTitle, fmt.Sprintf(c.codeNotYouBody, accountSupportEmail))

	return c.codeSubject, accountEmailLayout(c.lang, c.codePreheader, b.String(), html.EscapeString(c.codeFooter))
}

func buildTwoFactorNoticeEmail(msg TwoFactorNoticeEmail) (subject, body string) {
	c := twoFactorEmailLocale(msg.Language)
	notice, ok := c.notices[msg.Event]
	if !ok {
		notice = c.notices[TwoFactorEnabled]
	}
	at := msg.At
	if at.IsZero() {
		at = time.Now()
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 12px 0;font-size:22px;line-height:30px;font-weight:700;color:%s;">%s</td></tr>`,
		emailText, html.EscapeString(notice.title))
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 12px 0;font-size:15px;line-height:24px;color:%s;">%s</td></tr>`,
		emailMuted, html.EscapeString(fmt.Sprintf(notice.body, msg.To)))
	if msg.Event == TwoFactorRecoveryCodeUsed && msg.RecoveryCodesLeft >= 0 {
		fmt.Fprintf(&b, `<tr><td style="padding:0 0 12px 0;font-size:15px;line-height:24px;font-weight:600;color:%s;">%s</td></tr>`,
			emailText, html.EscapeString(c.recoveryCodesLeft(msg.RecoveryCodesLeft)))
	}
	fmt.Fprintf(&b, `<tr><td style="padding:0 0 24px 0;font-size:14px;line-height:22px;color:%s;">%s</td></tr>`,
		emailSubtle, html.EscapeString(fmt.Sprintf(c.when, at.UTC().Format(c.timeLayout))))
	writeTwoFactorNotYou(&b, c.noticeNotYou, fmt.Sprintf(c.noticeNotYouDo, accountSupportEmail))

	footer := html.EscapeString(fmt.Sprintf(c.noticeFooter, msg.To))
	return notice.subject, accountEmailLayout(c.lang, notice.title, b.String(), footer)
}

func (c twoFactorEmailCopy) recoveryCodesLeft(n int) string {
	switch {
	case n <= 0:
		return c.codesLeftNone
	case n == 1 && c.codesLeftOne != "":
		return c.codesLeftOne
	default:
		return fmt.Sprintf(c.codesLeft, n)
	}
}

// writeTwoFactorNotYou renders the "wasn't you" box. bodyHTML must already be
// safe HTML.
func writeTwoFactorNotYou(b *strings.Builder, title, bodyHTML string) {
	fmt.Fprintf(b, `<tr><td style="padding:0 0 8px 0;"><table role="presentation" width="100%%" cellspacing="0" cellpadding="0"><tr><td style="padding:16px 18px;border-radius:10px;background:%s;border:1px solid %s;"><div style="font-size:14px;line-height:22px;font-weight:700;color:%s;padding-bottom:4px;">%s</div><div style="font-size:14px;line-height:22px;color:%s;">%s</div></td></tr></table></td></tr>`,
		emailDangerSoft, emailDangerLine, emailDanger, html.EscapeString(title), emailText, bodyHTML)
}
