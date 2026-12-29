package service

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/language"
)

// ProjectCheckinInstructionsMax is the longest instructions text, in characters.
const ProjectCheckinInstructionsMax = 4000

// CheckinDailyTime is the local wall-clock time of a Daily check-in. Without
// one, a Daily check-in runs 24 hours after the previous slot.
type CheckinDailyTime struct {
	Time     string `json:"time"`
	Timezone string `json:"timezone"`
}

func (d CheckinDailyTime) Valid() bool {
	if len(d.Time) != 5 || d.Timezone == "" || d.Timezone == "Local" {
		return false
	}
	if _, err := time.Parse("15:04", d.Time); err != nil {
		return false
	}
	return ValidateTimezone(d.Timezone) == nil
}

func (d *CheckinDailyTime) JSON() []byte {
	if d == nil {
		return nil
	}
	data, _ := json.Marshal(d)
	return data
}

// NextProjectCheckin returns the first slot after now, before quiet hours. An
// interval counts from anchor, so catching up on a missed slot keeps its
// cadence. A daily time follows the clock and never drifts.
func NextProjectCheckin(intervalSeconds int32, dailyTime []byte, anchor, now time.Time) time.Time {
	if intervalSeconds <= 0 {
		intervalSeconds = ProjectCheckinDefaultInterval
	}
	if intervalSeconds == ProjectCheckinIntervalDaily {
		var at CheckinDailyTime
		if json.Unmarshal(dailyTime, &at) == nil && at.Valid() {
			hour, minute, _ := strings.Cut(at.Time, ":")
			next, err := NextOccurrenceAfterUTC(minute+" "+hour+" * * *", at.Timezone, now)
			if err == nil && !next.IsZero() {
				return next
			}
		}
	}
	interval := time.Duration(intervalSeconds) * time.Second
	return anchor.Add((now.Sub(anchor)/interval + 1) * interval)
}

// NormalizeProjectCheckinInstructions trims the owner's text. Empty means the
// default instructions. It reports false when the text is too long.
func NormalizeProjectCheckinInstructions(raw string) (string, bool) {
	text := strings.TrimSpace(raw)
	return text, utf8.RuneCountInString(text) <= ProjectCheckinInstructionsMax
}

var checkinInstructionsMatcher = language.NewMatcher([]language.Tag{
	language.English, // First is the fallback. Same order as below.
	language.SimplifiedChinese,
	language.TraditionalChinese,
	language.Japanese,
	language.Korean,
	language.French,
	language.Spanish,
	language.Russian,
	language.BrazilianPortuguese,
})

// supportedUILocales mirrors checkinInstructionsMatcher's exact order and
// `SUPPORTED_LOCALES` in packages/core/i18n/types.ts.
var supportedUILocales = [...]struct {
	tag   string
	label string
}{
	{tag: "en", label: "English (en)"},
	{tag: "zh-Hans", label: "Simplified Chinese (zh-Hans)"},
	{tag: "zh-Hant", label: "Traditional Chinese (zh-Hant)"},
	{tag: "ja", label: "Japanese (ja)"},
	{tag: "ko", label: "Korean (ko)"},
	{tag: "fr", label: "French (fr)"},
	{tag: "es", label: "Spanish (es)"},
	{tag: "ru", label: "Russian (ru)"},
	{tag: "pt-BR", label: "Brazilian Portuguese (pt-BR)"},
}

// ResolveSupportedUILocale matches a preference list of BCP-47 tags or
// Accept-Language headers against Multica's supported UI locales, returning
// both the canonical locale tag (e.g. "zh-Hans") and a prompt-ready display
// label (e.g. "Simplified Chinese (zh-Hans)"). Falls back to English when no
// supported tag matches.
func ResolveSupportedUILocale(languages ...string) (tag, label string) {
	_, index := language.MatchStrings(checkinInstructionsMatcher, languages...)
	entry := supportedUILocales[index]
	return entry.tag, entry.label
}

// defaultCheckinInstructions is what a project without its own instructions
// runs, and what the editor shows. Each argument is a language tag or an
// Accept-Language header, in order of preference.
func defaultCheckinInstructions(languages ...string) string {
	_, index := language.MatchStrings(checkinInstructionsMatcher, languages...)
	return defaultCheckinInstructionsText[index]
}

var defaultCheckinInstructionsText = [...]string{
	`Write the brief in this order:

1. What needs me: issues waiting for my decision or review, and blocked ones. Say why, and what I need to do.
2. Nudge assignees: when checks fail, there are conflicts or work has been stalled for a long time, and the assignee can fix it, comment on the issue asking them to continue. Then tell me who you nudged and why. Don't nudge work that is running, and don't nudge again if nothing has happened since the last time.
3. In progress and just finished: one sentence each.

Read the previous brief first, and fold anything unchanged into one sentence. If nothing is worth saying, don't send a brief.`,

	`按这个顺序写简报：

1. 需要我处理的：待拍板、待验收和卡住的任务。写清原因，以及我要做什么。
2. 去催负责人：检查没过、有冲突或停了很久，负责人自己能解决的，直接在任务里评论请对方继续，再告诉我催了谁、为什么。正在执行的不催，催过还没动静的不重复催。
3. 正在推进和刚收口的，各用一句话说明。

先看上一份简报，没有变化的事合并成一句。没有值得说的就不发。`,

	`依這個順序寫簡報：

1. 需要我處理的：待決定、待驗收和受阻的任務。寫清楚原因，以及我要做什麼。
2. 去催負責人：檢查沒過、有衝突或停滯很久，負責人自己能解決的，直接在任務裡留言請對方繼續，再告訴我催了誰、為什麼。正在執行的不催，催過還沒動靜的不重複催。
3. 正在推進和剛完成的，各用一句話說明。

先看上一份簡報，沒有變化的事合併成一句。沒有值得說的就不發。`,

	`次の順番で報告を書いてください。

1. 私の対応が必要なもの：判断待ち、レビュー待ち、ブロック中のタスク。理由と、私が何をすべきかを書いてください。
2. 担当者への催促：チェックの失敗、コンフリクト、長い停滞のうち担当者が自分で解決できるものは、タスクにコメントして続きを依頼し、誰になぜ催促したかを報告してください。実行中のものは催促せず、催促後に動きがないものを繰り返し催促しないでください。
3. 進行中のものと完了したばかりのもの：それぞれ 1 文で。

まず前回の報告を読み、変化のないものは 1 文にまとめてください。伝えるべきことがなければ送らないでください。`,

	`다음 순서로 보고서를 작성하세요.

1. 내가 처리해야 할 것: 결정 대기, 검토 대기, 차단된 작업. 이유와 내가 해야 할 일을 적으세요.
2. 담당자 재촉: 검사 실패, 충돌, 오랜 정체 중 담당자가 직접 해결할 수 있는 것은 작업에 댓글로 계속해 달라고 요청하고, 누구를 왜 재촉했는지 알려 주세요. 실행 중인 작업은 재촉하지 말고, 재촉한 뒤 변화가 없는 작업은 다시 재촉하지 마세요.
3. 진행 중이거나 방금 끝난 것: 각각 한 문장으로.

먼저 이전 보고서를 읽고, 변화가 없는 내용은 한 문장으로 합치세요. 알릴 내용이 없으면 보내지 마세요.`,

	`Rédigez le bilan dans cet ordre :

1. Ce qui m’attend : les tâches à trancher, à valider ou bloquées. Indiquez pourquoi et ce que je dois faire.
2. Relancer les responsables : si des vérifications échouent, s’il y a des conflits ou si le travail est à l’arrêt depuis longtemps, et que le responsable peut le régler, commentez la tâche pour lui demander de continuer, puis dites-moi qui vous avez relancé et pourquoi. Ne relancez pas un travail en cours d’exécution, ni une seconde fois si rien n’a bougé depuis.
3. En cours ou tout juste terminé : une phrase chacun.

Lisez d’abord le bilan précédent et regroupez en une phrase ce qui n’a pas changé. S’il n’y a rien d’utile à dire, n’envoyez rien.`,

	`Escribe el informe en este orden:

1. Lo que me necesita: tareas pendientes de mi decisión o revisión, y las bloqueadas. Explica por qué y qué tengo que hacer.
2. Avisar a los responsables: si fallan las comprobaciones, hay conflictos o el trabajo lleva mucho tiempo parado, y el responsable puede resolverlo, comenta en la tarea para pedirle que continúe y dime a quién avisaste y por qué. No avises si el trabajo está en ejecución ni repitas el aviso si no ha habido cambios desde el anterior.
3. En curso y recién terminado: una frase cada uno.

Lee primero el informe anterior y resume en una frase lo que no ha cambiado. Si no hay nada que contar, no envíes el informe.`,

	`Пишите сводку в таком порядке:

1. Что требует меня: задачи, которые ждут моего решения или проверки, и заблокированные. Укажите причину и что мне нужно сделать.
2. Напомнить исполнителям: если проверки не прошли, есть конфликты или работа давно стоит и исполнитель может исправить это сам, попросите его продолжить в комментарии к задаче, а затем сообщите мне, кому и почему вы напомнили. Не напоминайте о том, что уже выполняется, и не повторяйте напоминание, если с прошлого раза ничего не изменилось.
3. В работе и только что завершено: по одному предложению.

Сначала прочитайте предыдущую сводку и объедините всё, что не изменилось, в одно предложение. Если сообщать нечего, не отправляйте сводку.`,

	`Escreva o resumo nesta ordem:

1. O que precisa de mim: tarefas aguardando minha decisão ou revisão e as bloqueadas. Diga o motivo e o que preciso fazer.
2. Cobrar os responsáveis: se verificações falharem, houver conflitos ou o trabalho estiver parado há muito tempo, e o responsável puder resolver, comente na tarefa pedindo que continue e depois me diga quem você cobrou e por quê. Não cobre o que está em execução nem cobre de novo se nada mudou desde a última vez.
3. Em andamento e recém-concluído: uma frase para cada.

Leia primeiro o resumo anterior e junte em uma frase o que não mudou. Se não houver nada que valha a pena dizer, não envie o resumo.`,
}
