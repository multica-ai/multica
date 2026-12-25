package handler

import (
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/internal/service"
)

// guidedProjectCopy is what a person reads in the project onboarding creates
// (MUL-11767), in one language. %[1]s is the teammate's name throughout, and
// %[2]s in greeting the person's.
type guidedProjectCopy struct {
	title    string
	overview string
	greeting string
	// offline follows the greeting when the computer is not connected.
	offline string
}

var guidedProjectCopies = map[string]guidedProjectCopy{
	"en": {
		title: "Get the first thing done with %[1]s",
		overview: `## Goal

Pick one small thing you need to do soon, finish it with %[1]s, and end up with a result you can use.

## Steps

- [ ] Pick one small thing
- [ ] See how %[1]s plans to do it, and say go
- [ ] Look at the result: ask for changes or accept it

## How we work

- %[1]s suggests first and only starts once you agree
- One thing at a time, and you see it before anyone else
- What %[1]s reads in your apps stays in your chat with %[1]s

## When it's done

This project is finished when you accept the first result.`,
		greeting: `Hi %[2]s, I'm %[1]s, and I'll take you through this project.

We're doing just one thing: pick something small you need to do soon, and finish it. The steps are on the right, and you can change them any time.`,
		offline: "I'll start as soon as your computer is connected.",
	},
	"zh": {
		title: "和 %[1]s 做成第一件事",
		overview: `## 目标

挑一件你最近要做的小事，和 %[1]s 一起做完，拿到一份能直接用的成果。

## 步骤

- [ ] 选一件小事
- [ ] 看 %[1]s 打算怎么做，同意后开工
- [ ] 看成果，提意见或收下

## 怎么配合

- %[1]s 先提建议，你同意后才动手
- 一次只做一件事，做完先给你看
- 从你的应用里读到的内容，只在你和 %[1]s 的对话里说

## 到哪算完

你收下第一份成果，这个项目就完成了。`,
		greeting: `你好%[2]s，我是 %[1]s，这个项目由我带你做。

我们只做一件事：挑一件你最近要做的小事，把它做完。步骤写在右边，你随时可以改。`,
		offline: "电脑连上后，我就开始。",
	},
	"ja": {
		title: "%[1]s と最初のひとつをやり遂げる",
		overview: `## 目標

近いうちにやる小さなことをひとつ選び、%[1]s と一緒に終わらせて、そのまま使える成果を手に入れます。

## ステップ

- [ ] 小さなことをひとつ選ぶ
- [ ] %[1]s の進め方を見て、よければ開始する
- [ ] 成果を見て、直しを頼むか受け取る

## 進め方

- %[1]s はまず提案し、あなたが同意してから手を動かします
- 一度にひとつだけ。できたら最初にあなたに見せます
- あなたのアプリで読んだ内容は、あなたと %[1]s のチャットの中だけで話します

## 完了の目安

最初の成果を受け取ったら、このプロジェクトは完了です。`,
		greeting: `こんにちは、%[2]sさん。%[1]s です。このプロジェクトは私が案内します。

やることはひとつだけ。近いうちにやる小さなことを選んで、終わらせましょう。ステップは右側にあり、いつでも変更できます。`,
		offline: "パソコンがつながったら、すぐに始めます。",
	},
	"ko": {
		title: "%[1]s와 첫 번째 일 끝내기",
		overview: `## 목표

곧 해야 하는 작은 일 하나를 골라 %[1]s와 함께 끝내고, 바로 쓸 수 있는 결과를 얻습니다.

## 단계

- [ ] 작은 일 하나 고르기
- [ ] %[1]s의 계획을 보고 동의하면 시작하기
- [ ] 결과를 보고 수정을 요청하거나 받기

## 함께 일하는 방법

- %[1]s는 먼저 제안하고, 동의한 뒤에만 시작합니다
- 한 번에 한 가지만 하고, 끝나면 먼저 보여 드립니다
- 내 앱에서 읽은 내용은 나와 %[1]s의 대화에서만 이야기합니다

## 완료 기준

첫 결과를 받으면 이 프로젝트는 완료입니다.`,
		greeting: `안녕하세요 %[2]s님, 저는 %[1]s이고 이 프로젝트를 안내해 드립니다.

할 일은 하나뿐입니다. 곧 해야 하는 작은 일을 골라 끝내는 것입니다. 단계는 오른쪽에 있고 언제든 바꿀 수 있습니다.`,
		offline: "컴퓨터가 연결되면 바로 시작하겠습니다.",
	},
}

func teammateName(name string) string {
	if name = strings.TrimSpace(name); name == "" {
		return service.MikaDefaultName
	}
	return name
}

func guidedProjectTitle(language, teammate string) string {
	return fmt.Sprintf(guidedProjectCopies[language].title, teammateName(teammate))
}

func guidedProjectOverview(language, teammate string) string {
	return fmt.Sprintf(guidedProjectCopies[language].overview, escapeMarkdownInline(teammateName(teammate)))
}

func guidedProjectGreeting(language, teammate, person string, online bool) string {
	c := guidedProjectCopies[language]
	text := fmt.Sprintf(c.greeting, escapeMarkdownInline(teammateName(teammate)), escapeMarkdownInline(strings.TrimSpace(person)))
	if !online {
		text += "\n\n" + c.offline
	}
	return text
}

// renameInGuidedProject carries a teammate's new name into the title and
// overview it was written into. Only the title and lines still exactly as the
// product wrote them follow; anything a person edited is theirs. A ticked step
// is still the product's line.
func renameInGuidedProject(title, overview, oldName, newName string) (string, string) {
	lines := map[string]string{}
	for language := range guidedProjectCopies {
		if title == guidedProjectTitle(language, oldName) {
			title = guidedProjectTitle(language, newName)
		}
		was := strings.Split(guidedProjectOverview(language, oldName), "\n")
		now := strings.Split(guidedProjectOverview(language, newName), "\n")
		for i := range was {
			lines[was[i]] = now[i]
			if step, ok := strings.CutPrefix(was[i], "- [ ] "); ok {
				lines["- [x] "+step] = "- [x] " + strings.TrimPrefix(now[i], "- [ ] ")
			}
		}
	}
	current := strings.Split(overview, "\n")
	for i, line := range current {
		if renamed, ok := lines[line]; ok {
			current[i] = renamed
		}
	}
	return title, strings.Join(current, "\n")
}
