package service

type authEmailCopy struct {
	codeSubject, codeTitle, codeExpiry, codeIgnore string
	inviteSubject, inviteTitle, inviteIntro        string
	inviteAction, inviteSignIn                     string
}

// Match the saved user-language values used by account-deletion emails.
// New users and languages without a translation keep the existing English copy.
func authEmailLocale(language string) authEmailCopy {
	switch language {
	case "zh-Hans":
		return authEmailCopy{
			codeSubject:   "Multica 登录验证码",
			codeTitle:     "你的登录验证码",
			codeExpiry:    "验证码 10 分钟内有效。",
			codeIgnore:    "如果不是你本人操作，请忽略这封邮件。",
			inviteSubject: "%s 邀请你加入工作区 \"%s\" · Multica",
			inviteTitle:   "邀请你加入工作区 \"%s\"",
			inviteIntro:   "<strong>%s</strong> 邀请你加入 Multica 工作区 <strong>%s</strong>。",
			inviteAction:  "接受邀请",
			inviteSignIn:  "你需要先登录，才能接受或拒绝邀请。",
		}
	case "zh-Hant":
		return authEmailCopy{
			codeSubject:   "Multica 登入驗證碼",
			codeTitle:     "你的登入驗證碼",
			codeExpiry:    "驗證碼 10 分鐘內有效。",
			codeIgnore:    "如果不是你本人操作，請忽略這封郵件。",
			inviteSubject: "%s 邀請你加入工作區 \"%s\" · Multica",
			inviteTitle:   "邀請你加入工作區 \"%s\"",
			inviteIntro:   "<strong>%s</strong> 邀請你加入 Multica 工作區 <strong>%s</strong>。",
			inviteAction:  "接受邀請",
			inviteSignIn:  "你需要先登入，才能接受或拒絕邀請。",
		}
	default:
		return authEmailCopy{
			codeSubject:   "Your Multica verification code",
			codeTitle:     "Your verification code",
			codeExpiry:    "This code expires in 10 minutes.",
			codeIgnore:    "If you didn't request this code, you can safely ignore this email.",
			inviteSubject: "%s invited you to %s on Multica",
			inviteTitle:   "You're invited to join %s",
			inviteIntro:   "<strong>%s</strong> invited you to collaborate in the <strong>%s</strong> workspace on Multica.",
			inviteAction:  "Accept invitation",
			inviteSignIn:  "You'll need to sign in to accept or decline the invitation.",
		}
	}
}
