import { AlarmClock, BellOff, Blocks, CalendarDays, CircleDot, CircleHelp, CirclePause, CodeXml, Command, CreditCard, FileText, Flag, Folder, FolderKanban, Gauge, Globe, History, Inbox, KeyRound, Layers, ListChecks, ListPlus, Lock, MessageSquarePlus, Mic, Monitor, Palette, PanelLeft, PanelRight, Pin, Plug, Quote, Server, Sparkles, SquarePlus, Target, Terminal, Undo2, Users, WeChat, Workflow, type IconComponent } from "@multica/ui/icons";
import type { SupportedLocale } from "@multica/core/i18n";
import type { WorkspacePaths } from "@multica/core/paths";
import type { ReleaseStamp } from "@multica/core/whats-new";
import { AGENT_QUESTIONS_HERO, ANNOTATIONS_HERO, BILLING_HERO, BLOCK_EDITING_HERO, CHAT_STEERING_HERO, CHAT_WAKEUP_HERO, DOCS_HERO, ENVIRONMENTS_HERO, FILE_SPLIT_HERO, INBOX_TABS_HERO, INBOX_TRIAGE_HERO, ISSUE_RELATIONS_HERO, MULTICA_MCP_HERO, NATURAL_DATES_HERO, PINNED_COMMENTS_HERO, PROJECT_FOLDERS_HERO, PROJECT_OVERVIEW_HERO, QUICK_SWITCH_HERO, SKILL_TRIGGER_HERO, SNOOZE_HERO, THEMES_HERO, VOICE_HERO, WEIXIN_HERO, WORKFLOW_ROUTING_HERO, type WhatsNewHero } from "./heroes";

export interface HighlightCopy {
  title: string;
  /** How to use it, in one or two sentences — not what changed internally. */
  body: string;
}

export type HighlightAction =
  | { kind: "command-palette" }
  | { kind: "route"; to: (paths: WorkspacePaths) => string }
  | { kind: "external"; href: string };

export interface WhatsNewHighlight {
  /** Stable within its release; used as the React key and in tests. */
  id: string;
  icon: IconComponent;
  /** English is required; production entries in WHATS_NEW_RELEASES must cover every SupportedLocale. */
  copy: { en: HighlightCopy } & Partial<Record<SupportedLocale, HighlightCopy>>;
  action?: HighlightAction;
  /** Puts the highlight in the What's new deck; highlights without one stay in the panel. */
  hero?: WhatsNewHero;
}

export interface WhatsNewRelease extends ReleaseStamp {
  highlights: WhatsNewHighlight[];
}

/** The first release dealt as a corner deck; see WHATS_NEW_RELEASES. */
export const WHATS_NEW_DECK_SINCE = "0.9.0";

/**
 * In-app highlights per release, newest first. Not the changelog: only
 * user-visible changes worth discovering, with copy that
 * says how to use the feature. Fix-only releases get no entry, so they are
 * never marked as new in the panel. Versions and dates must
 * match the changelog entry the highlights come from.
 *
 * From WHATS_NEW_DECK_SINCE on, every entry needs at least one highlight with
 * hero art: only those reach the corner deck, and an entry without one would
 * reach users only through the Help menu.
 */
export type CompleteWhatsNewRelease = Omit<WhatsNewRelease, "highlights"> & {
  highlights: (Omit<WhatsNewHighlight, "copy"> & {
    copy: Record<SupportedLocale, HighlightCopy>;
  })[];
};

export const WHATS_NEW_RELEASES: CompleteWhatsNewRelease[] = [
  {
    version: "0.17.1",
    date: "2026-12-21",
    highlights: [
      {
        id: "files-beside-conversation",
        icon: PanelRight,
        hero: FILE_SPLIT_HERO,
        copy: {
          en: {
            title: "Read files beside the conversation",
            body: "In a wide window, open a Markdown or PDF attachment in Chat or an issue and it opens next to the discussion, so you can keep replying. Enlarge an image and click Write a reply to answer from there.",
          },
          "zh-Hans": {
            title: "在对话旁阅读文件",
            body: "窗口够宽时，在聊天或任务中打开 Markdown 或 PDF 附件，文件会在讨论旁展开，可以边看边回复。放大图片后点「写回复」，就能在图片下方直接回复。",
          },
          "zh-Hant": {
            title: "在對話旁閱讀檔案",
            body: "視窗夠寬時，在聊天或任務中開啟 Markdown 或 PDF 附件，檔案會在討論旁展開，可以邊看邊回覆。放大圖片後點選「寫回覆」，就能在圖片下方直接回覆。",
          },
          ja: {
            title: "会話の横でファイルを読む",
            body: "ウィンドウが広いときにチャットやタスクで Markdown や PDF の添付ファイルを開くと、会話の横に表示され、読みながら返信できます。画像を拡大して「返信を書く」をクリックすると、その場で返信できます。",
          },
          ko: {
            title: "대화 옆에서 파일 읽기",
            body: "창이 넓을 때 채팅이나 태스크에서 Markdown 또는 PDF 첨부 파일을 열면 대화 옆에 열려, 읽으면서 답할 수 있습니다. 이미지를 확대하고 '답장 작성'을 누르면 그 자리에서 답장할 수 있습니다.",
          },
          fr: {
            title: "Lisez les fichiers à côté de la conversation",
            body: "Dans une fenêtre assez large, une pièce jointe Markdown ou PDF ouverte dans une discussion ou une tâche s'affiche à côté des échanges, et vous pouvez continuer à répondre. Agrandissez une image et cliquez sur Répondre pour répondre depuis l'image.",
          },
          es: {
            title: "Lee archivos junto a la conversación",
            body: "En una ventana amplia, abre un adjunto Markdown o PDF en un chat o una tarea y se mostrará junto a la conversación para que sigas respondiendo. Amplía una imagen y haz clic en Responder para contestar desde ahí.",
          },
          ru: {
            title: "Читайте файлы рядом с обсуждением",
            body: "В широком окне вложение Markdown или PDF из чата или задачи открывается рядом с обсуждением, и можно отвечать, не закрывая его. Увеличьте изображение и нажмите «Написать ответ», чтобы ответить прямо под ним.",
          },
          "pt-BR": {
            title: "Leia arquivos ao lado da conversa",
            body: "Em uma janela larga, abra um anexo Markdown ou PDF no chat ou em uma tarefa e ele aparece ao lado da conversa, para você continuar respondendo. Amplie uma imagem e clique em Responder para responder dali.",
          },
        },
      },
      {
        id: "natural-dates",
        icon: CalendarDays,
        hero: NATURAL_DATES_HERO,
        copy: {
          en: {
            title: "Type dates in plain words",
            body: "When you snooze, set a due date, or pick a wakeup time, type something like fri 3pm, next week, or dec 25. The time it means shows up right away; press Enter to use it.",
          },
          "zh-Hans": {
            title: "用日常说法输入日期",
            body: "延后、设置截止日期或选择唤醒时间时，直接输入「周五下午3点」「下周」或 dec 25 这样的说法，下方会立即显示对应时间，按 Enter 即可使用。",
          },
          "zh-Hant": {
            title: "用日常說法輸入日期",
            body: "延後、設定截止日期或選擇喚醒時間時，直接輸入「週五下午3點」「下週」或 dec 25 這樣的說法，下方會立即顯示對應時間，按 Enter 即可使用。",
          },
          ja: {
            title: "日付を普段の言葉で入力",
            body: "スヌーズ、期限、ウェイクアップの時刻を設定するときに、fri 3pm、next week、dec 25 のように入力できます。該当する日時がすぐに表示され、Enter で確定します。",
          },
          ko: {
            title: "날짜를 평소 말하듯 입력하기",
            body: "다시 알림, 마감일, 깨우기 시간을 정할 때 fri 3pm, next week, dec 25처럼 입력하세요. 해당 시각이 바로 표시되고, Enter를 누르면 적용됩니다.",
          },
          fr: {
            title: "Saisissez les dates en langage courant",
            body: "Pour reporter, fixer une date d'échéance ou choisir l'heure d'un réveil, tapez par exemple lundi, fri 3pm ou dec 25. Le moment correspondant s'affiche aussitôt ; appuyez sur Entrée pour l'utiliser.",
          },
          es: {
            title: "Escribe fechas con tus palabras",
            body: "Al posponer, fijar una fecha de entrega o elegir la hora de una activación, escribe algo como lunes, fri 3pm o dec 25. Verás al instante la hora que corresponde; pulsa Intro para usarla.",
          },
          ru: {
            title: "Вводите даты своими словами",
            body: "Когда откладываете уведомление, задаёте срок выполнения или время будильника, введите, например, monday, fri 3pm или dec 25. Нужное время сразу появится ниже — нажмите Enter, чтобы применить его.",
          },
          "pt-BR": {
            title: "Digite datas com suas palavras",
            body: "Ao adiar, definir uma data de vencimento ou escolher o horário de uma retomada, digite algo como monday, fri 3pm ou dec 25. O horário correspondente aparece na hora; pressione Enter para usá-lo.",
          },
        },
      },
      {
        id: "settings-search",
        icon: Command,
        action: { kind: "command-palette" },
        copy: {
          en: {
            title: "Find settings from the command bar",
            body: "Open the command bar and type the name of a setting, like time zone or shortcuts, to jump straight to it.",
          },
          "zh-Hans": {
            title: "在命令栏里直接找设置",
            body: "打开命令栏，输入「时区」「快捷键」等设置名称，就能直接跳到对应位置。",
          },
          "zh-Hant": {
            title: "在命令列裡直接找設定",
            body: "打開命令列，輸入「時區」「快捷鍵」等設定名稱，就能直接跳到對應位置。",
          },
          ja: {
            title: "コマンドバーから設定を探す",
            body: "コマンドバーを開いて「タイムゾーン」や「ショートカット」などの設定名を入力すると、その設定にすぐ移動できます。",
          },
          ko: {
            title: "명령 바에서 설정 찾기",
            body: "명령 바를 열고 시간대나 단축키처럼 설정 이름을 입력하면 해당 설정으로 바로 이동합니다.",
          },
          fr: {
            title: "Trouvez un paramètre depuis la barre de commandes",
            body: "Ouvrez la barre de commandes et tapez le nom d'un paramètre, comme fuseau horaire ou raccourcis, pour y accéder directement.",
          },
          es: {
            title: "Busca en la configuración desde la barra de comandos",
            body: "Abre la barra de comandos y escribe el nombre de una opción, como zona horaria o atajos, para ir directamente a ella.",
          },
          ru: {
            title: "Ищите настройки в командной панели",
            body: "Откройте командную панель и введите название настройки, например «часовой пояс» или «горячие клавиши», чтобы сразу перейти к ней.",
          },
          "pt-BR": {
            title: "Encontre configurações na barra de comandos",
            body: "Abra a barra de comandos e digite o nome de uma configuração, como fuso horário ou atalhos, para ir direto a ela.",
          },
        },
      },
    ],
  },
  {
    version: "0.17.0",
    date: "2026-12-18",
    highlights: [
      {
        id: "agent-questions",
        icon: CircleHelp,
        hero: AGENT_QUESTIONS_HERO,
        copy: {
          en: {
            title: "Answer agents' questions in one click",
            body: "When an agent needs your decision, it asks on the issue with a question card, which also lands in your inbox. Pick an option or write your own answer, then click Submit answer and the agent continues.",
          },
          "zh-Hans": {
            title: "一键回答智能体的提问",
            body: "智能体需要你拍板时，会在任务里发出提问卡片，同时出现在你的收件箱。选一个选项或自己写答案，点「提交回答」后智能体就会接着做。",
          },
          "zh-Hant": {
            title: "一鍵回答 AI 代理的提問",
            body: "AI 代理需要你拍板時，會在任務中發出提問卡片，同時出現在你的收件箱。選一個選項或自己寫答案，點選「提交回答」後 AI 代理就會接著做。",
          },
          ja: {
            title: "エージェントの質問にワンクリックで回答",
            body: "エージェントが判断を求めるときは、タスクに質問カードを投稿し、インボックスにも届きます。選択肢を選ぶか自分で回答を書き、「回答を送信」をクリックするとエージェントが作業を続けます。",
          },
          ko: {
            title: "에이전트 질문에 한 번에 답하기",
            body: "에이전트가 결정이 필요하면 태스크에 질문 카드를 올리고 인박스에도 알려 줍니다. 선택지를 고르거나 직접 답을 적은 뒤 '답변 보내기'를 누르면 에이전트가 이어서 작업합니다.",
          },
          fr: {
            title: "Répondez aux questions des agents en un clic",
            body: "Quand un agent a besoin d'une décision, il pose une carte de question sur la tâche, qui arrive aussi dans votre boîte de réception. Choisissez une option ou écrivez votre réponse, puis cliquez sur Envoyer la réponse : l'agent reprend.",
          },
          es: {
            title: "Responde a las preguntas de los agentes con un clic",
            body: "Cuando un agente necesita una decisión, publica una tarjeta de pregunta en la tarea, que también llega a tu bandeja de entrada. Elige una opción o escribe tu respuesta y haz clic en Enviar respuesta para que el agente continúe.",
          },
          ru: {
            title: "Отвечайте на вопросы агентов в один клик",
            body: "Когда агенту нужно ваше решение, он задаёт вопрос карточкой в задаче, и она приходит во «Входящие». Выберите вариант или напишите свой ответ и нажмите «Отправить ответ» — агент продолжит работу.",
          },
          "pt-BR": {
            title: "Responda às perguntas dos agentes com um clique",
            body: "Quando um agente precisa de uma decisão, ele publica um cartão de pergunta na tarefa, que também chega à sua caixa de entrada. Escolha uma opção ou escreva sua resposta e clique em Enviar resposta para o agente continuar.",
          },
        },
      },
      {
        id: "status-auto-start",
        icon: CirclePause,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=workflows` },
        copy: {
          en: {
            title: "Choose which statuses start agents",
            body: "Owners and admins can open Settings → Workflows and switch off Auto-start for a status in the Status library. Agents assigned to issues in that status stay paused until the issue moves on.",
          },
          "zh-Hans": {
            title: "选择哪些状态自动触发智能体",
            body: "所有者和管理员可以在「设置 → 工作流」的「状态库」里关闭某个状态的「自动触发」。分配到这个状态下任务的智能体会保持待命，直到任务移出该状态。",
          },
          "zh-Hant": {
            title: "選擇哪些狀態自動觸發 AI 代理",
            body: "所有者和管理員可以在「設定 → 工作流」的「狀態庫」中關閉某個狀態的「自動觸發」。指派到這個狀態下任務的 AI 代理會保持待命，直到任務移出該狀態。",
          },
          ja: {
            title: "エージェントを自動開始するステータスを選ぶ",
            body: "オーナーと管理者は「設定 → ワークフロー」の「ステータスライブラリ」で、ステータスごとに「自動開始」をオフにできます。そのステータスのタスクに割り当てたエージェントは、タスクが移動するまで待機します。",
          },
          ko: {
            title: "에이전트를 자동 시작할 상태 고르기",
            body: "소유자와 관리자는 '설정 → 워크플로'의 '상태 라이브러리'에서 상태별로 '자동 시작'을 끌 수 있습니다. 그 상태의 태스크에 배정된 에이전트는 태스크가 다른 상태로 옮겨질 때까지 대기합니다.",
          },
          fr: {
            title: "Choisissez les états qui démarrent les agents",
            body: "Les propriétaires et administrateurs peuvent ouvrir Paramètres → Workflows et désactiver Démarrage auto pour un état dans la Bibliothèque d’états. Les agents assignés aux tâches dans cet état restent en pause jusqu'à ce que la tâche en sorte.",
          },
          es: {
            title: "Elige qué estados inician agentes",
            body: "Los propietarios y administradores pueden abrir Configuración → Flujos de trabajo y desactivar Inicio auto para un estado en la Biblioteca de estados. Los agentes asignados a tareas en ese estado esperan hasta que la tarea salga de él.",
          },
          ru: {
            title: "Выберите статусы с автозапуском агентов",
            body: "Владельцы и администраторы могут в разделе «Настройки → Рабочие процессы» отключить «Автозапуск» для статуса в «Библиотеке статусов». Агенты, назначенные на задачи в этом статусе, ждут, пока задача не перейдёт в другой статус.",
          },
          "pt-BR": {
            title: "Escolha quais status iniciam agentes",
            body: "Proprietários e administradores podem abrir Configurações → Fluxos de trabalho e desativar Início auto para um status na Biblioteca de status. Agentes atribuídos a tarefas nesse status ficam em espera até a tarefa sair dele.",
          },
        },
      },
      {
        id: "skill-trigger",
        icon: Sparkles,
        hero: SKILL_TRIGGER_HERO,
        copy: {
          en: {
            title: "Type $ to use a skill",
            body: "In chat or an issue comment, type $ and pick a skill. A workspace skill the agent doesn't have is added for that run only, if both of you can access it.",
          },
          "zh-Hans": {
            title: "输入 $ 调用 skill",
            body: "在聊天或任务评论中输入 $ 并选择 skill。智能体还没启用的工作区 skill，在双方都有权限时只用于这一次运行。",
          },
          "zh-Hant": {
            title: "輸入 $ 調用 skill",
            body: "在聊天或任務留言中輸入 $ 並選擇 skill。AI 代理還沒啟用的工作區 skill，在雙方都有權限時只用於這一次執行。",
          },
          ja: {
            title: "$ を入力して skill を使う",
            body: "チャットやタスクのコメントで $ を入力して skill を選びます。エージェントでまだ有効になっていないワークスペースの skill も、双方に権限があればその実行だけに使われます。",
          },
          ko: {
            title: "$를 입력해 skill 쓰기",
            body: "채팅이나 태스크 댓글에서 $를 입력하고 skill을 고르세요. 에이전트에 아직 없는 워크스페이스 skill도 양측 권한이 있으면 이번 실행에만 적용됩니다.",
          },
          fr: {
            title: "Tapez $ pour utiliser un skill",
            body: "Dans une discussion ou un commentaire de tâche, tapez $ et choisissez un skill. Un skill de l'espace que l'agent n'a pas est ajouté pour cette exécution seulement, si vous y avez accès tous les deux.",
          },
          es: {
            title: "Escribe $ para usar una skill",
            body: "En un chat o en un comentario de una tarea, escribe $ y elige una skill. Una skill del espacio que el agente no tiene se añade solo para esa ejecución, si ambas partes tienen acceso.",
          },
          ru: {
            title: "Введите $, чтобы использовать навык",
            body: "В чате или комментарии к задаче введите $ и выберите навык. Навык пространства, которого нет у агента, подключается только к этому запуску, если доступ есть у обеих сторон.",
          },
          "pt-BR": {
            title: "Digite $ para usar uma skill",
            body: "No chat ou em um comentário de tarefa, digite $ e escolha uma skill. Uma skill do espaço que o agente não tem é adicionada só para essa execução, se ambos tiverem acesso.",
          },
        },
      },
    ],
  },
  {
    version: "0.16.0",
    date: "2026-12-15",
    highlights: [
      {
        id: "workspace-plans",
        icon: CreditCard,
        hero: BILLING_HERO,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=billing` },
        copy: {
          en: {
            title: "Choose a plan for your workspace",
            body: "On Multica Cloud, owners and admins can open Settings → Billing to try Business free for 14 days, upgrade, or buy more autopilot runs. Agents and runtimes are unlimited on every plan.",
          },
          "zh-Hans": {
            title: "为工作区选择套餐",
            body: "在 Multica Cloud 上，所有者和管理员可以在「设置 → 账单与套餐」免费试用 Business 14 天、升级套餐或加购自动化运行次数。所有套餐的智能体与运行时均不限量。",
          },
          "zh-Hant": {
            title: "為工作區選擇方案",
            body: "在 Multica Cloud 上，所有者和管理員可以在「設定 → 帳單與套餐」免費試用 Business 14 天、升級方案或加購自動化執行次數。所有方案的 AI 代理與執行環境均不限量。",
          },
          ja: {
            title: "ワークスペースのプランを選ぶ",
            body: "Multica Cloud では、オーナーと管理者が「設定 → 請求とプラン」で Business を 14 日間無料で試したり、アップグレードしたり、自動化の実行回数を追加購入したりできます。エージェントとランタイムはどのプランでも無制限です。",
          },
          ko: {
            title: "워크스페이스 요금제 고르기",
            body: "Multica Cloud에서는 소유자와 관리자가 '설정 → 결제 및 요금제'에서 Business를 14일 동안 무료로 체험하거나, 업그레이드하거나, 자동화 실행 횟수를 추가 구매할 수 있습니다. 에이전트와 런타임은 모든 요금제에서 무제한입니다.",
          },
          fr: {
            title: "Choisissez le forfait de votre espace",
            body: "Sur Multica Cloud, les propriétaires et administrateurs peuvent ouvrir Paramètres → Facturation pour essayer Business gratuitement pendant 14 jours, changer de forfait ou acheter des exécutions d'automatisation. Agents et environnements d'exécution sont illimités sur tous les forfaits.",
          },
          es: {
            title: "Elige el plan de tu espacio",
            body: "En Multica Cloud, los propietarios y administradores pueden abrir Configuración → Facturación para probar Business gratis durante 14 días, actualizar el plan o comprar más ejecuciones de automatización. Los agentes y entornos de ejecución son ilimitados en todos los planes.",
          },
          ru: {
            title: "Выберите тариф для пространства",
            body: "В Multica Cloud владельцы и администраторы могут в разделе «Настройки → Оплата» бесплатно попробовать Business 14 дней, повысить тариф или купить дополнительные запуски автоматизации. Агенты и среды выполнения не ограничены ни на одном тарифе.",
          },
          "pt-BR": {
            title: "Escolha o plano do seu espaço",
            body: "No Multica Cloud, proprietários e administradores podem abrir Configurações → Faturamento para testar o Business grátis por 14 dias, fazer upgrade ou comprar mais execuções de automação. Agentes e runtimes são ilimitados em todos os planos.",
          },
        },
      },
      {
        id: "cli-remote-login",
        icon: Terminal,
        copy: {
          en: {
            title: "Sign in to the CLI without a browser",
            body: "In an SSH session, container, or cloud machine, run multica login --remote. Open the link on any device, click Authorize, and paste the code into the terminal.",
          },
          "zh-Hans": {
            title: "无需浏览器即可登录 CLI",
            body: "在 SSH 会话、容器或云主机上运行 multica login --remote。在任意设备上打开链接并点击「授权」，再把登录码粘贴回终端即可。",
          },
          "zh-Hant": {
            title: "無需瀏覽器即可登入 CLI",
            body: "在 SSH 工作階段、容器或雲端主機上執行 multica login --remote。在任意裝置上開啟連結並點選「授權」，再把登入碼貼回終端機即可。",
          },
          ja: {
            title: "ブラウザーなしで CLI にサインイン",
            body: "SSH セッション、コンテナ、クラウドのマシンで multica login --remote を実行します。任意の端末でリンクを開いて「承認」をクリックし、表示されたコードをターミナルに貼り付けます。",
          },
          ko: {
            title: "브라우저 없이 CLI에 로그인",
            body: "SSH 세션, 컨테이너, 클라우드 머신에서 multica login --remote를 실행하세요. 아무 기기에서 링크를 열고 '승인'을 누른 뒤, 표시된 코드를 터미널에 붙여 넣으면 됩니다.",
          },
          fr: {
            title: "Connectez le CLI sans navigateur",
            body: "Dans une session SSH, un conteneur ou une machine cloud, lancez multica login --remote. Ouvrez le lien sur n'importe quel appareil, cliquez sur Autoriser, puis collez le code dans le terminal.",
          },
          es: {
            title: "Inicia sesión en la CLI sin navegador",
            body: "En una sesión SSH, un contenedor o una máquina en la nube, ejecuta multica login --remote. Abre el enlace en cualquier dispositivo, haz clic en Autorizar y pega el código en la terminal.",
          },
          ru: {
            title: "Вход в CLI без браузера",
            body: "В SSH-сессии, контейнере или на облачной машине запустите multica login --remote. Откройте ссылку на любом устройстве, нажмите «Авторизовать» и вставьте код в терминал.",
          },
          "pt-BR": {
            title: "Entre na CLI sem navegador",
            body: "Em uma sessão SSH, um contêiner ou uma máquina na nuvem, execute multica login --remote. Abra o link em qualquer dispositivo, clique em Autorizar e cole o código no terminal.",
          },
        },
      },
    ],
  },
  {
    version: "0.15.1",
    date: "2026-12-14",
    highlights: [
      {
        id: "workflow-routing",
        icon: Workflow,
        hero: WORKFLOW_ROUTING_HERO,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=workflows` },
        copy: {
          en: {
            title: "Let agents choose a workflow's next step",
            body: "In Settings → Workflows, open a step handed to an agent and set Next step to By instructions. In What this step does, say where the issue should go; type # to reference a step.",
          },
          "zh-Hans": {
            title: "让智能体决定工作流的下一步",
            body: "在「设置 → 工作流」里打开交给智能体的步骤，把「下一步」设为「按说明判断」。在「这一步要做什么」里写明任务该去哪，输入 # 即可引用步骤。",
          },
          "zh-Hant": {
            title: "讓 AI 代理決定工作流的下一步",
            body: "在「設定 → 工作流」中打開交給 AI 代理的步驟，把「下一步」設為「按說明判斷」。在「這一步要做什麼」裡寫明任務該去哪，輸入 # 即可引用步驟。",
          },
          ja: {
            title: "次のステップをエージェントに任せる",
            body: "「設定 → ワークフロー」でエージェントに引き継ぐステップを開き、「次のステップ」を「説明に従って判断」にします。「このステップでやること」にタスクの行き先を書き、# を入力するとステップを参照できます。",
          },
          ko: {
            title: "워크플로의 다음 단계를 에이전트에게 맡기기",
            body: "'설정 → 워크플로'에서 에이전트에게 인계하는 단계를 열고 '다음 단계'를 '설명에 따라 판단'으로 바꾸세요. '이 단계에서 할 일'에 태스크가 갈 곳을 적고, #을 입력하면 단계를 참조할 수 있습니다.",
          },
          fr: {
            title: "Laissez les agents choisir l'étape suivante",
            body: "Dans Paramètres → Workflows, ouvrez une étape confiée à un agent et réglez Étape suivante sur Selon les instructions. Dans Ce que fait cette étape, indiquez où doit aller la tâche ; tapez # pour citer une étape.",
          },
          es: {
            title: "Deja que los agentes elijan el siguiente paso",
            body: "En Configuración → Flujos de trabajo, abre un paso asignado a un agente y pon Siguiente paso en Según las instrucciones. En Qué hace este paso, indica adónde debe ir la tarea; escribe # para citar un paso.",
          },
          ru: {
            title: "Пусть агент выбирает следующий шаг",
            body: "В разделе «Настройки → Рабочие процессы» откройте этап, переданный агенту, и для «Следующий шаг» выберите «По инструкциям». В поле «Что нужно сделать на этом этапе» укажите, куда отправить задачу; чтобы сослаться на шаг, введите #.",
          },
          "pt-BR": {
            title: "Deixe os agentes escolherem a próxima etapa",
            body: "Em Configurações → Fluxos de trabalho, abra uma etapa entregue a um agente e defina Próxima etapa como Pelas instruções. Em O que esta etapa faz, diga para onde a tarefa deve ir; digite # para citar uma etapa.",
          },
        },
      },
    ],
  },
  {
    version: "0.15.0",
    date: "2026-12-11",
    highlights: [
      {
        id: "multica-mcp",
        icon: Plug,
        hero: MULTICA_MCP_HERO,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=multica-mcp` },
        copy: {
          en: {
            title: "Connect your AI tools to Multica",
            body: "Open Settings → Multica MCP, copy the URL into Claude Code, Codex, Cursor, or another MCP client, and approve it in your browser. The client can then read and update your issues and docs.",
          },
          "zh-Hans": {
            title: "把你的 AI 工具连接到 Multica",
            body: "打开「设置 → Multica MCP」，把 URL 复制到 Claude Code、Codex、Cursor 或其他 MCP 客户端，再在浏览器里授权。之后客户端就能读取和更新你的任务与文档。",
          },
          "zh-Hant": {
            title: "把你的 AI 工具連接到 Multica",
            body: "打開「設定 → Multica MCP」，把 URL 複製到 Claude Code、Codex、Cursor 或其他 MCP 用戶端，再在瀏覽器中授權。之後用戶端就能讀取和更新你的任務與文件。",
          },
          ja: {
            title: "AI ツールを Multica に接続",
            body: "「設定 → Multica MCP」で URL をコピーして Claude Code、Codex、Cursor などの MCP クライアントに貼り付け、ブラウザーで承認します。以降はクライアントからタスクやドキュメントを読んだり更新したりできます。",
          },
          ko: {
            title: "AI 도구를 Multica에 연결하기",
            body: "'설정 → Multica MCP'에서 URL을 복사해 Claude Code, Codex, Cursor 등 MCP 클라이언트에 붙여 넣고 브라우저에서 승인하세요. 이후 클라이언트에서 태스크와 문서를 읽고 수정할 수 있습니다.",
          },
          fr: {
            title: "Connectez vos outils d'IA à Multica",
            body: "Ouvrez Paramètres → Multica MCP, copiez l'URL dans Claude Code, Codex, Cursor ou un autre client MCP, puis autorisez-le dans votre navigateur. Le client peut ensuite lire et modifier vos tâches et vos documents.",
          },
          es: {
            title: "Conecta tus herramientas de IA a Multica",
            body: "Abre Configuración → Multica MCP, copia la URL en Claude Code, Codex, Cursor u otro cliente MCP y autorízalo en tu navegador. Después, el cliente podrá leer y actualizar tus tareas y documentos.",
          },
          ru: {
            title: "Подключите свои ИИ-инструменты к Multica",
            body: "Откройте «Настройки → Multica MCP», скопируйте URL в Claude Code, Codex, Cursor или другой MCP-клиент и подтвердите доступ в браузере. После этого клиент сможет читать и обновлять ваши задачи и документы.",
          },
          "pt-BR": {
            title: "Conecte suas ferramentas de IA ao Multica",
            body: "Abra Configurações → Multica MCP, copie a URL para o Claude Code, o Codex, o Cursor ou outro cliente MCP e autorize no navegador. Depois, o cliente pode ler e atualizar suas tarefas e documentos.",
          },
          id: {
            title: "Hubungkan alat AI Anda ke Multica",
            body: "Buka Pengaturan → Multica MCP, salin URL ke Claude Code, Codex, Cursor, atau klien MCP lain, lalu setujui di browser Anda. Klien tersebut kemudian dapat membaca dan memperbarui issue dan dokumen Anda.",
          },
        },
      },
      {
        id: "personal-docs",
        icon: Lock,
        action: { kind: "route", to: (p) => p.docs() },
        copy: {
          en: {
            title: "Keep docs to yourself",
            body: "In Docs, choose New personal doc to write under Only me, where only you and agents you run can see it. When it's ready, choose Publish to workspace; its link and history stay the same.",
          },
          "zh-Hans": {
            title: "只给自己看的文档",
            body: "在「知识库」里选择「新建个人文档」，它会放在「仅自己」下，只有你和你运行的智能体能看到。写好后选择「发布到工作区」，链接和历史版本都不变。",
          },
          "zh-Hant": {
            title: "只給自己看的文件",
            body: "在「知識庫」中選擇「新增個人文件」，它會放在「僅自己」下，只有你和你執行的 AI 代理看得到。寫好後選擇「發布到工作區」，連結和歷史版本都不變。",
          },
          ja: {
            title: "自分だけのドキュメント",
            body: "「ドキュメント」で「個人ドキュメントを作成」を選ぶと「自分のみ」に作成され、自分と自分が実行するエージェントだけが見られます。準備ができたら「ワークスペースに公開」を選びます。リンクと履歴はそのまま残ります。",
          },
          ko: {
            title: "나만 보는 문서",
            body: "'문서'에서 '개인 문서 만들기'를 고르면 '나만 보기'에 만들어지며, 나와 내가 실행한 에이전트만 볼 수 있습니다. 준비되면 '워크스페이스에 공개'를 고르세요. 링크와 기록은 그대로 유지됩니다.",
          },
          fr: {
            title: "Gardez des documents pour vous",
            body: "Dans Documents, choisissez Nouveau document personnel pour écrire dans Moi uniquement, visible seulement par vous et les agents que vous lancez. Quand il est prêt, choisissez Publier dans l'espace ; son lien et son historique ne changent pas.",
          },
          es: {
            title: "Documentos solo para ti",
            body: "En Documentos, elige Nuevo documento personal para escribir en Solo yo, donde solo tú y los agentes que ejecutas pueden verlo. Cuando esté listo, elige Publicar en el espacio; su enlace y su historial no cambian.",
          },
          ru: {
            title: "Документы только для себя",
            body: "В разделе «Документы» выберите «Новый личный документ», чтобы писать в разделе «Только я»: его видите только вы и агенты, которых вы запускаете. Когда документ готов, выберите «Опубликовать в пространстве» — ссылка и история сохранятся.",
          },
          "pt-BR": {
            title: "Documentos só para você",
            body: "Em Documentos, escolha Novo documento pessoal para escrever em Somente eu, onde só você e os agentes que você executa podem ver. Quando estiver pronto, escolha Publicar no espaço; o link e o histórico continuam os mesmos.",
          },
          id: {
            title: "Simpan dokumen untuk diri sendiri",
            body: "Di Dok, pilih Dokumen pribadi baru untuk menulis di bawah Hanya saya, yang hanya dapat dilihat oleh Anda dan agent yang Anda jalankan. Setelah siap, pilih Terbitkan ke workspace; tautan dan riwayatnya tetap sama.",
          },
        },
      },
      {
        id: "doc-create-issue",
        icon: SquarePlus,
        action: { kind: "route", to: (p) => p.docs() },
        copy: {
          en: {
            title: "Turn doc text into issues",
            body: "In a doc, select some text or hover an unchecked to-do, then click Create issue. The new issue is linked right where you made it.",
          },
          "zh-Hans": {
            title: "从文档文字直接创建任务",
            body: "在文档里选中一段文字，或把鼠标移到未勾选的待办项上，再点「创建任务」。新任务的链接会出现在原处。",
          },
          "zh-Hant": {
            title: "從文件文字直接建立任務",
            body: "在文件中選取一段文字，或把滑鼠移到未勾選的待辦項目上，再點「建立任務」。新任務的連結會出現在原處。",
          },
          ja: {
            title: "ドキュメントの文章からタスクを作成",
            body: "ドキュメントでテキストを選択するか、未完了の ToDo にカーソルを合わせて「タスクを作成」を押します。新しいタスクへのリンクがその場所に入ります。",
          },
          ko: {
            title: "문서 내용으로 태스크 만들기",
            body: "문서에서 텍스트를 선택하거나 체크하지 않은 할 일에 마우스를 올린 뒤, 나타나는 만들기 버튼을 누르세요. 새 태스크의 링크가 그 자리에 들어갑니다.",
          },
          fr: {
            title: "Transformez le texte d'un document en tâches",
            body: "Dans un document, sélectionnez du texte ou survolez une case à cocher non cochée, puis cliquez sur le bouton de création qui apparaît. Le lien vers la nouvelle tâche s'insère à cet endroit.",
          },
          es: {
            title: "Convierte texto de un documento en tareas",
            body: "En un documento, selecciona texto o pasa el cursor sobre una casilla sin marcar y haz clic en el botón de crear que aparece. El enlace a la nueva tarea queda en ese mismo lugar.",
          },
          ru: {
            title: "Создавайте задачи из текста документа",
            body: "Выделите текст в документе или наведите курсор на невыполненный пункт списка дел и нажмите «Создать задачу». Ссылка на новую задачу появится прямо на этом месте.",
          },
          "pt-BR": {
            title: "Transforme texto de documentos em tarefas",
            body: "Em um documento, selecione um trecho ou passe o mouse sobre um item de lista não marcado e clique em Criar tarefa. O link da nova tarefa aparece no mesmo lugar.",
          },
          id: {
            title: "Ubah teks dokumen menjadi issue",
            body: "Di dokumen, pilih teks atau arahkan kursor ke to-do yang belum dicentang, lalu klik Buat issue. Issue baru tertaut tepat di tempat Anda membuatnya.",
          },
        },
      },
    ],
  },
  {
    version: "0.14.3",
    date: "2026-12-09",
    highlights: [
      {
        id: "block-editing",
        icon: Blocks,
        hero: BLOCK_EDITING_HERO,
        copy: {
          en: {
            title: "Write in blocks in issues, projects, and docs",
            body: "Type / in an issue description, project overview, or doc to add a callout, toggle, or code block, and drag the handle beside a block to move it. Type # to link another issue.",
          },
          "zh-Hans": {
            title: "任务、项目和文档都能按块编辑",
            body: "在任务描述、项目概览或文档里输入 /，可插入提示块、折叠块或代码块；拖动内容块旁的手柄即可移动它。输入 # 可链接其他任务。",
          },
          "zh-Hant": {
            title: "任務、專案和文件都能按區塊編輯",
            body: "在任務描述、專案概覽或文件中輸入 /，可插入提示區塊、摺疊區塊或程式碼區塊；拖曳區塊旁的把手即可移動它。輸入 # 可連結其他任務。",
          },
          ja: {
            title: "タスク、プロジェクト、ドキュメントをブロックで編集",
            body: "タスクの説明、プロジェクトの概要、ドキュメントで / を入力すると、コールアウト、トグル、コードブロックを追加できます。ブロック横のハンドルをドラッグすると移動でき、# で別のタスクにリンクできます。",
          },
          ko: {
            title: "태스크, 프로젝트, 문서를 블록으로 편집하기",
            body: "태스크 설명, 프로젝트 개요, 문서에서 /를 입력해 콜아웃, 토글, 코드 블록을 추가하고, 블록 옆 핸들을 드래그해 옮기세요. #을 입력하면 다른 태스크를 연결할 수 있습니다.",
          },
          fr: {
            title: "Écrivez en blocs dans les tâches, les projets et les documents",
            body: "Tapez / dans la description d'une tâche, l'aperçu d'un projet ou un document pour ajouter un encadré, une section dépliable ou un bloc de code, et faites glisser la poignée d'un bloc pour le déplacer. Tapez # pour lier une autre tâche.",
          },
          es: {
            title: "Escribe en bloques en tareas, proyectos y documentos",
            body: "Escribe / en la descripción de una tarea, el resumen de un proyecto o un documento para añadir un aviso, un desplegable o un bloque de código, y arrastra el asa de un bloque para moverlo. Escribe # para enlazar otra tarea.",
          },
          ru: {
            title: "Пишите блоками в задачах, проектах и документах",
            body: "Введите / в описании задачи, обзоре проекта или документе, чтобы добавить выноску, спойлер или блок кода, и перетащите маркер рядом с блоком, чтобы его переместить. Введите #, чтобы сослаться на другую задачу.",
          },
          "pt-BR": {
            title: "Escreva em blocos em tarefas, projetos e documentos",
            body: "Digite / na descrição de uma tarefa, na visão geral de um projeto ou em um documento para adicionar um destaque, um bloco recolhível ou um bloco de código, e arraste a alça de um bloco para movê-lo. Digite # para vincular outra tarefa.",
          },
          id: {
            title: "Tulis dalam blok di issue, proyek, dan dokumen",
            body: "Ketik / di deskripsi issue, ringkasan proyek, atau dokumen untuk menambahkan callout, toggle, atau blok kode, lalu seret gagang di samping blok untuk memindahkannya. Ketik # untuk menautkan issue lain.",
          },
        },
      },
      {
        id: "issue-undo",
        icon: Undo2,
        copy: {
          en: {
            title: "Undo changes to issues",
            body: "After you change an issue's status, assignee, priority, or project, drag it on a board, or edit several at once, click Undo on the notice, or press Z while it shows.",
          },
          "zh-Hans": {
            title: "撤销任务改动",
            body: "修改任务的状态、负责人、优先级或项目，在看板上拖动任务，或批量编辑之后，趁提示还在时点「撤销」或按 Z 即可恢复。",
          },
          "zh-Hant": {
            title: "復原任務變更",
            body: "修改任務的狀態、負責人、優先順序或專案，在看板上拖曳任務，或批次編輯之後，趁提示還在時點「復原」或按 Z 即可還原。",
          },
          ja: {
            title: "タスクの変更を元に戻す",
            body: "タスクのステータス、担当者、優先度、プロジェクトを変えたり、ボードでドラッグしたり、まとめて編集したりしたあと、通知が出ている間に「元に戻す」を押すか Z キーを押します。",
          },
          ko: {
            title: "태스크 변경 되돌리기",
            body: "태스크의 상태, 담당자, 우선순위, 프로젝트를 바꾸거나 보드에서 드래그하거나 여러 개를 한 번에 편집한 뒤, 알림이 떠 있는 동안 '실행 취소'를 누르거나 Z를 누르세요.",
          },
          fr: {
            title: "Annulez les changements sur les tâches",
            body: "Après avoir changé le statut, l'assigné, la priorité ou le projet d'une tâche, l'avoir déplacée sur un tableau ou modifié plusieurs tâches à la fois, cliquez sur Annuler dans la notification, ou appuyez sur Z tant qu'elle est affichée.",
          },
          es: {
            title: "Deshaz cambios en las tareas",
            body: "Después de cambiar el estado, el responsable, la prioridad o el proyecto de una tarea, arrastrarla en un tablero o editar varias a la vez, haz clic en Deshacer en el aviso, o pulsa Z mientras se muestra.",
          },
          ru: {
            title: "Отменяйте изменения задач",
            body: "Изменили статус, исполнителя, приоритет или проект задачи, перетащили её на доске или отредактировали несколько задач сразу? Пока видно уведомление, нажмите «Отменить» или клавишу Z.",
          },
          "pt-BR": {
            title: "Desfaça alterações em tarefas",
            body: "Depois de mudar o status, o responsável, a prioridade ou o projeto de uma tarefa, arrastá-la em um quadro ou editar várias de uma vez, clique em Desfazer no aviso, ou pressione Z enquanto ele aparece.",
          },
          id: {
            title: "Urungkan perubahan issue",
            body: "Setelah Anda mengubah status, assignee, prioritas, atau proyek sebuah issue, menyeretnya di board, atau mengedit beberapa sekaligus, klik Urungkan pada notifikasi, atau tekan Z selagi notifikasi tampil.",
          },
        },
      },
      {
        id: "desktop-tray",
        icon: Monitor,
        copy: {
          en: {
            title: "Check local runs from the menu bar",
            body: "In the desktop app, click the Multica icon in the macOS menu bar or the Windows and Linux system tray to see runs in progress on this computer, jump to one, or start, restart, or stop the local daemon.",
          },
          "zh-Hans": {
            title: "在菜单栏查看本地运行",
            body: "在桌面端点击 macOS 菜单栏或 Windows、Linux 系统托盘里的 Multica 图标，可查看这台电脑上正在进行的运行并直接跳转，也能启动、重启或停止本地守护进程。",
          },
          "zh-Hant": {
            title: "在選單列查看本地執行",
            body: "在桌面端點選 macOS 選單列或 Windows、Linux 系統匣中的 Multica 圖示，可查看這台電腦上正在進行的執行並直接跳轉，也能啟動、重新啟動或停止本地守護程序。",
          },
          ja: {
            title: "メニューバーからローカルの実行を確認",
            body: "デスクトップアプリで、macOS のメニューバーか Windows・Linux のシステムトレイにある Multica アイコンをクリックすると、このコンピューターで進行中の実行を確認して移動したり、ローカルデーモンを起動・再起動・停止したりできます。",
          },
          ko: {
            title: "메뉴 막대에서 로컬 실행 확인하기",
            body: "데스크톱 앱에서 macOS 메뉴 막대나 Windows·Linux 시스템 트레이의 Multica 아이콘을 누르면, 이 컴퓨터에서 진행 중인 실행을 보고 바로 이동하거나 로컬 데몬을 시작, 재시작, 중지할 수 있습니다.",
          },
          fr: {
            title: "Suivez les exécutions locales depuis la barre des menus",
            body: "Dans l'app de bureau, cliquez sur l'icône Multica dans la barre des menus de macOS ou la zone de notification de Windows et Linux pour voir les exécutions en cours sur cet ordinateur, ouvrir l'une d'elles, ou démarrer, redémarrer ou arrêter le daemon local.",
          },
          es: {
            title: "Consulta las ejecuciones locales desde la barra de menús",
            body: "En la app de escritorio, haz clic en el icono de Multica en la barra de menús de macOS o en la bandeja del sistema de Windows y Linux para ver las ejecuciones en curso en este equipo, abrir una, o iniciar, reiniciar o detener el daemon local.",
          },
          ru: {
            title: "Следите за локальными запусками из строки меню",
            body: "В десктопном приложении нажмите значок Multica в строке меню macOS или в системном трее Windows и Linux, чтобы увидеть текущие запуски на этом компьютере, перейти к любому из них, а также запустить, перезапустить или остановить локальный демон.",
          },
          "pt-BR": {
            title: "Acompanhe execuções locais pela barra de menus",
            body: "No app desktop, clique no ícone do Multica na barra de menus do macOS ou na bandeja do sistema do Windows e do Linux para ver as execuções em andamento neste computador, abrir uma delas, ou iniciar, reiniciar ou parar o daemon local.",
          },
          id: {
            title: "Pantau run lokal dari menu bar",
            body: "Di aplikasi desktop, klik ikon Multica di menu bar macOS atau tray sistem Windows dan Linux untuk melihat run yang sedang berjalan di komputer ini, membukanya, atau memulai, memulai ulang, dan menghentikan daemon lokal.",
          },
        },
      },
    ],
  },
  {
    version: "0.14.2",
    date: "2026-12-08",
    highlights: [
      {
        id: "pinned-comments",
        icon: Pin,
        hero: PINNED_COMMENTS_HERO,
        copy: {
          en: {
            title: "Pin the comments that matter",
            body: "Open a comment's ⋯ menu or right-click it, then choose Pin to top. Up to three pinned comments sit at the top of Activity; click one to jump to it. Agents read them first.",
          },
          "zh-Hans": {
            title: "置顶关键评论",
            body: "在评论的 ⋯ 菜单或右键菜单中选择「置顶」。每个任务最多置顶三条，显示在「动态」顶部，点击即可跳到原评论。智能体也会先读这些评论。",
          },
          "zh-Hant": {
            title: "置頂關鍵留言",
            body: "在留言的 ⋯ 選單或右鍵選單中選擇「置頂」。每個任務最多置頂三則，顯示在「動態」頂部，點選即可跳到原留言。AI 代理也會先讀這些留言。",
          },
          ja: {
            title: "大事なコメントをピン留め",
            body: "コメントの ⋯ メニューか右クリックで「ピン留め」を選びます。1 つのタスクで最大 3 件が「アクティビティ」の上部に並び、クリックすると元のコメントに移動します。エージェントもまずピン留めされたコメントを読みます。",
          },
          ko: {
            title: "중요한 댓글 고정하기",
            body: "댓글의 ⋯ 메뉴나 오른쪽 클릭 메뉴에서 '상단에 고정'을 고르세요. 태스크마다 최대 3개가 '활동' 맨 위에 표시되고, 누르면 원래 댓글로 이동합니다. 에이전트도 고정된 댓글을 먼저 읽습니다.",
          },
          fr: {
            title: "Épinglez les commentaires importants",
            body: "Dans le menu ⋯ d'un commentaire ou d'un clic droit, choisissez Épingler en haut. Jusqu'à trois commentaires s'affichent en haut d'Activité ; cliquez sur l'un d'eux pour y aller. Les agents les lisent en premier.",
          },
          es: {
            title: "Fija los comentarios importantes",
            body: "En el menú ⋯ de un comentario o con clic derecho, elige Fijar arriba. Hasta tres comentarios quedan al principio de Actividad; haz clic en uno para ir a él. Los agentes los leen primero.",
          },
          ru: {
            title: "Закрепляйте важные комментарии",
            body: "В меню ⋯ комментария или по правому клику выберите «Закрепить наверху». До трёх комментариев показываются вверху раздела «Активность»; нажмите на любой, чтобы перейти к нему. Агенты читают их первыми.",
          },
          "pt-BR": {
            title: "Fixe os comentários importantes",
            body: "No menu ⋯ de um comentário ou com o botão direito, escolha Fixar no topo. Até três comentários ficam no topo de Atividade; clique em um para ir até ele. Os agentes os leem primeiro.",
          },
          id: {
            title: "Sematkan komentar yang penting",
            body: "Buka menu ⋯ sebuah komentar atau klik kanan, lalu pilih Sematkan di atas. Hingga tiga komentar tersemat berada di bagian atas Aktivitas; klik salah satunya untuk melompat ke sana. Agent membacanya lebih dulu.",
          },
        },
      },
      {
        id: "chat-issue-preview",
        icon: PanelRight,
        action: { kind: "route", to: (p) => p.chat() },
        copy: {
          en: {
            title: "Preview issues without leaving chat",
            body: "Hover an issue mentioned in a conversation and choose Preview, or Shift+Click it. It opens beside the chat, and J or K moves to the other issues the conversation mentions.",
          },
          "zh-Hans": {
            title: "不离开聊天就能预览任务",
            body: "把鼠标悬停在对话里提到的任务上，点「预览」，或按住 Shift 点击。任务会在聊天旁打开，按 J、K 可切换到对话里提到的其他任务。",
          },
          "zh-Hant": {
            title: "不離開聊天就能預覽任務",
            body: "將滑鼠懸停在對話中提到的任務上，點「預覽」，或按住 Shift 點選。任務會在聊天旁開啟，按 J、K 可切換到對話中提到的其他任務。",
          },
          ja: {
            title: "チャットを離れずにタスクをプレビュー",
            body: "会話で言及されたタスクにポインターを合わせて「プレビュー」を選ぶか、Shift キーを押しながらクリックします。チャットの横に開き、J / K で会話に出てくるほかのタスクに移れます。",
          },
          ko: {
            title: "채팅을 떠나지 않고 태스크 미리보기",
            body: "대화에 언급된 태스크에 포인터를 올리고 '미리보기'를 누르거나 Shift를 누른 채 클릭하세요. 채팅 옆에 열리고, J/K로 대화에 나온 다른 태스크로 이동할 수 있습니다.",
          },
          fr: {
            title: "Prévisualisez une tâche sans quitter la discussion",
            body: "Survolez une tâche mentionnée dans une conversation et choisissez Aperçu, ou faites Maj+clic dessus. Elle s'ouvre à côté de la discussion, et J ou K passent aux autres tâches mentionnées.",
          },
          es: {
            title: "Previsualiza tareas sin salir del chat",
            body: "Pasa el puntero sobre una tarea mencionada en una conversación y elige Vista previa, o haz Mayús+clic. Se abre junto al chat, y J o K te llevan a las demás tareas mencionadas.",
          },
          ru: {
            title: "Просматривайте задачи, не выходя из чата",
            body: "Наведите указатель на задачу, упомянутую в разговоре, и выберите «Предпросмотр» или нажмите на неё с Shift. Она откроется рядом с чатом, а J и K переключают на другие упомянутые задачи.",
          },
          "pt-BR": {
            title: "Pré-visualize tarefas sem sair do chat",
            body: "Passe o cursor sobre uma tarefa mencionada na conversa e escolha Pré-visualizar, ou use Shift+clique. Ela abre ao lado do chat, e J ou K levam às outras tarefas mencionadas.",
          },
          id: {
            title: "Pratinjau issue tanpa meninggalkan chat",
            body: "Arahkan kursor ke issue yang disebut dalam percakapan lalu pilih Pratinjau, atau Shift+Klik. Issue terbuka di samping chat, dan J atau K berpindah ke issue lain yang disebut dalam percakapan.",
          },
        },
      },
      {
        id: "bulk-agent-env",
        icon: KeyRound,
        action: { kind: "route", to: (p) => p.agents() },
        copy: {
          en: {
            title: "Set environment variables on many agents",
            body: "In Agents, select the agents, then choose Environment variables to set or remove the same variables on all of them. You see what changes for each agent before you apply.",
          },
          "zh-Hans": {
            title: "一次给多个智能体设置环境变量",
            body: "在「智能体」中选中要改的智能体，点「环境变量」，即可统一设置或删除相同的变量。应用前可以看到每个智能体会有哪些变化。",
          },
          "zh-Hant": {
            title: "一次為多個 AI 代理設定環境變數",
            body: "在「AI 代理」中選取要修改的 AI 代理，點「環境變數」，即可統一設定或刪除相同的變數。套用前可以看到每個 AI 代理會有哪些變化。",
          },
          ja: {
            title: "複数のエージェントに環境変数をまとめて設定",
            body: "「エージェント」で対象のエージェントを選び、「環境変数」から同じ変数をまとめて設定・削除できます。適用する前に、エージェントごとの変更内容を確認できます。",
          },
          ko: {
            title: "여러 에이전트에 환경 변수 한 번에 설정하기",
            body: "'에이전트'에서 원하는 에이전트를 선택한 뒤 '환경 변수'를 눌러 같은 변수를 한꺼번에 설정하거나 삭제하세요. 적용하기 전에 에이전트별로 무엇이 바뀌는지 볼 수 있습니다.",
          },
          fr: {
            title: "Définissez des variables d'environnement sur plusieurs agents",
            body: "Dans Agents, sélectionnez les agents, puis choisissez Variables d'environnement pour définir ou retirer les mêmes variables sur tous. Vous voyez ce qui change pour chaque agent avant d'appliquer.",
          },
          es: {
            title: "Define variables de entorno en varios agentes",
            body: "En Agentes, selecciona los agentes y elige Variables de entorno para definir o quitar las mismas variables en todos. Antes de aplicar, ves qué cambia en cada agente.",
          },
          ru: {
            title: "Задавайте переменные окружения сразу нескольким агентам",
            body: "В разделе «Агенты» выберите нужных агентов и нажмите «Переменные окружения», чтобы задать или удалить одни и те же переменные у всех. Перед применением видно, что изменится у каждого агента.",
          },
          "pt-BR": {
            title: "Defina variáveis de ambiente em vários agentes",
            body: "Em Agentes, selecione os agentes e escolha Variáveis de ambiente para definir ou remover as mesmas variáveis em todos. Antes de aplicar, você vê o que muda em cada agente.",
          },
          id: {
            title: "Atur variabel lingkungan untuk banyak agent",
            body: "Di Agent, pilih beberapa agent lalu pilih Variabel lingkungan untuk mengatur atau menghapus variabel yang sama pada semuanya. Anda melihat perubahan untuk setiap agent sebelum menerapkannya.",
          },
        },
      },
    ],
  },
  {
    version: "0.14.0",
    date: "2026-12-02",
    highlights: [
      {
        id: "workspace-docs",
        icon: FileText,
        hero: DOCS_HERO,
        action: { kind: "route", to: (p) => p.docs() },
        copy: {
          en: {
            title: "Write docs with your team and agents",
            body: "Click Docs in the app rail to keep notes, decisions, and runbooks. Select text and choose Comment to discuss it, and @-mention an agent there to hand it the edit.",
          },
          "zh-Hans": {
            title: "和团队、智能体一起写文档",
            body: "点击应用侧栏的「知识库」，记录笔记、决策和操作手册。选中文字后点「评论」即可讨论，在评论里 @ 智能体就能让它来改。",
          },
          "zh-Hant": {
            title: "和團隊、AI 代理一起寫文件",
            body: "點選應用側欄的「知識庫」，記錄筆記、決策和操作手冊。選取文字後點「評論」即可討論，在評論裡 @ AI 代理就能讓它來改。",
          },
          ja: {
            title: "チームやエージェントとドキュメントを書く",
            body: "アプリレールの「ドキュメント」から、メモや決定事項、手順書を残せます。テキストを選んで「コメント」を押すと議論でき、そこでエージェントを @メンションすると編集を任せられます。",
          },
          ko: {
            title: "팀, 에이전트와 함께 문서 쓰기",
            body: "앱 레일의 '문서'에서 메모, 결정 사항, 런북을 남기세요. 텍스트를 선택하고 '댓글'을 누르면 논의할 수 있고, 거기서 에이전트를 @멘션하면 수정을 맡길 수 있습니다.",
          },
          fr: {
            title: "Rédigez des documents avec votre équipe et vos agents",
            body: "Cliquez sur Documents dans la barre d'applications pour garder notes, décisions et procédures. Sélectionnez du texte puis Commenter pour en discuter, et mentionnez un agent avec @ pour lui confier la modification.",
          },
          es: {
            title: "Escribe documentos con tu equipo y tus agentes",
            body: "Haz clic en Documentos en la barra de aplicaciones para guardar notas, decisiones y procedimientos. Selecciona texto y elige Comentar para hablarlo, y menciona a un agente con @ para encargarle el cambio.",
          },
          ru: {
            title: "Пишите документы вместе с командой и агентами",
            body: "Нажмите «Документы» на панели приложения, чтобы вести заметки, решения и инструкции. Выделите текст и выберите «Комментировать», чтобы обсудить его, а упомяните агента через @, чтобы поручить ему правку.",
          },
          "pt-BR": {
            title: "Escreva documentos com sua equipe e seus agentes",
            body: "Clique em Documentos na barra lateral do app para registrar anotações, decisões e procedimentos. Selecione um trecho e escolha Comentar para iniciar uma discussão. No comentário, mencione um agente com @ para pedir que ele faça a edição.",
          },
          id: {
            title: "Tulis dokumen bersama tim dan agent",
            body: "Klik Dok di app rail untuk menyimpan catatan, keputusan, dan runbook. Pilih teks lalu pilih Komentar untuk mendiskusikannya, dan @-mention agent di sana untuk menyerahkan penyuntingan kepadanya.",
          },
        },
      },
    ],
  },
  {
    version: "0.13.0",
    date: "2026-11-25",
    highlights: [
      {
        id: "issue-relations",
        icon: Flag,
        hero: ISSUE_RELATIONS_HERO,
        copy: {
          en: {
            title: "Let an issue wait for others",
            body: "In an issue's menu, choose Relations → Wait for another task, or add one under Relations in its sidebar. When those issues end, an agent assignee starts on its own and a person is notified.",
          },
          "zh-Hans": {
            title: "让任务等其他任务完成再开始",
            body: "在任务菜单中选择「关系 → 等待其他任务」，或在侧栏的「关系」里添加。这些任务结束后，负责的智能体会自动开始，负责的成员会收到通知。",
          },
          "zh-Hant": {
            title: "讓任務等其他任務完成再開始",
            body: "在任務選單中選擇「關係 → 等待其他任務」，或在側欄的「關係」裡新增。這些任務結束後，負責的 AI 代理會自動開始，負責的成員會收到通知。",
          },
          ja: {
            title: "ほかのタスクが終わるまで待たせる",
            body: "タスクのメニューで「関係 → 他のタスクを待つ」を選ぶか、サイドバーの「関係」から追加します。待っているタスクが終わると、担当のエージェントが自動で開始し、担当者が人なら通知が届きます。",
          },
          ko: {
            title: "다른 태스크가 끝날 때까지 기다리게 하기",
            body: "태스크 메뉴에서 '관계 → 다른 작업 기다리기'를 고르거나 사이드바의 '관계'에서 추가하세요. 기다리던 태스크가 끝나면 담당 에이전트가 자동으로 시작하고, 담당자가 사람이면 알림을 받습니다.",
          },
          fr: {
            title: "Faites attendre une tâche",
            body: "Dans le menu d'une tâche, choisissez Relations → Attendre une autre tâche, ou ajoutez-en une sous Relations dans sa barre latérale. Quand ces tâches se terminent, l'agent assigné démarre tout seul et une personne assignée est notifiée.",
          },
          es: {
            title: "Haz que una tarea espere a otras",
            body: "En el menú de una tarea, elige Relaciones → Esperar a otra tarea, o añade una en Relaciones de su barra lateral. Cuando esas tareas terminan, el agente asignado empieza solo y, si es una persona, recibe un aviso.",
          },
          ru: {
            title: "Задача может ждать другие",
            body: "В меню задачи выберите «Связи → Ждать другую задачу» или добавьте связь в разделе «Связи» на боковой панели. Когда эти задачи завершатся, назначенный агент начнёт работу сам, а назначенный человек получит уведомление.",
          },
          "pt-BR": {
            title: "Deixe uma tarefa aguardar outras",
            body: "No menu da tarefa, escolha Relações → Aguardar outra tarefa ou adicione uma relação em Relações na barra lateral. Quando essas tarefas terminarem, o agente responsável começa automaticamente e a pessoa atribuída é notificada.",
          },
          id: {
            title: "Biarkan tugas menunggu tugas lain",
            body: "Di menu tugas, pilih Relasi → Tunggu tugas lain, atau tambahkan di Relasi pada sidebarnya. Saat tugas-tugas itu selesai, agent penerima tugas dimulai otomatis dan penerima tugas manusia diberi tahu.",
          },
        },
      },
      {
        id: "squad-direct-handoff",
        icon: Users,
        action: { kind: "route", to: (p) => p.squads() },
        copy: {
          en: {
            title: "Let squad members hand off directly",
            body: "If you manage a squad, open it and set Collaboration to Members hand off directly. Members then pass the issue to each other, and the leader steps in only when a limit is reached or a run fails.",
          },
          "zh-Hans": {
            title: "让小队成员直接交接",
            body: "如果你管理一个小队，打开它，把「协作方式」设为「成员直接交接」。成员之间会直接传递任务，只有达到上限或运行失败时才交回队长。",
          },
          "zh-Hant": {
            title: "讓小隊成員直接交接",
            body: "如果你管理一個小隊，打開它，把「協作方式」設為「成員直接交接」。成員之間會直接傳遞任務，只有達到上限或執行失敗時才交回隊長。",
          },
          ja: {
            title: "スクワッドのメンバー同士で直接引き継ぐ",
            body: "スクワッドを管理している場合は、スクワッドを開いて「連携方法」を「メンバーが直接引き継ぐ」にします。メンバー同士でタスクを受け渡し、上限に達したときや実行が失敗したときだけリーダーが引き取ります。",
          },
          ko: {
            title: "스쿼드 멤버끼리 바로 인계하기",
            body: "스쿼드를 관리한다면 스쿼드를 열고 '협업 방식'을 '멤버가 직접 인계'로 바꾸세요. 멤버끼리 태스크를 넘기고, 한도에 도달하거나 실행이 실패할 때만 리더가 이어받습니다.",
          },
          fr: {
            title: "Laissez les membres d'un squad se passer la main",
            body: "Si vous gérez un squad, ouvrez-le et réglez Collaboration sur Les membres se passent la main. Les membres se transmettent alors la tâche, et le chef n'intervient que si une limite est atteinte ou qu'une exécution échoue.",
          },
          es: {
            title: "Deja que los miembros del squad se pasen el trabajo",
            body: "Si gestionas un squad, ábrelo y pon Colaboración en Los miembros se pasan el trabajo. Así los miembros se pasan la tarea entre ellos, y el líder solo interviene si se alcanza un límite o falla una ejecución.",
          },
          ru: {
            title: "Участники команды передают работу напрямую",
            body: "Если вы управляете командой, откройте её и в разделе «Совместная работа» выберите «Участники передают напрямую». Участники будут передавать задачу друг другу, а лидер подключится, только если достигнут лимит или запуск завершился ошибкой.",
          },
          "pt-BR": {
            title: "Permita repasse direto entre membros do squad",
            body: "Se você gerencia um squad, abra-o e defina Colaboração como Membros fazem repasse direto. Os membros passam a tarefa entre si, e o líder só intervém quando um limite é atingido ou uma execução falha.",
          },
          id: {
            title: "Biarkan anggota squad serah terima langsung",
            body: "Jika Anda mengelola squad, buka squad itu dan atur Kolaborasi ke Anggota serah terima langsung. Anggota lalu menyerahkan issue satu sama lain, dan leader baru turun tangan saat batas tercapai atau run gagal.",
          },
        },
      },
      {
        id: "chat-wakeup-timing",
        icon: AlarmClock,
        action: { kind: "route", to: (p) => p.chat() },
        copy: {
          en: {
            title: "Change when a wakeup checks back",
            body: "In a chat, open Wakeups from the strip above the message box or the alarm clock in the header, then click the clock beside a wakeup to change its timing.",
          },
          "zh-Hans": {
            title: "修改唤醒的时间",
            body: "在聊天中，点输入框上方的提示条或页头的闹钟打开「唤醒」，再点某条唤醒旁的时钟即可修改时间。",
          },
          "zh-Hant": {
            title: "修改喚醒的時間",
            body: "在聊天中，點輸入框上方的提示列或頁首的鬧鐘開啟「喚醒」，再點某則喚醒旁的時鐘即可修改時間。",
          },
          ja: {
            title: "ウェイクアップの時間を変更",
            body: "チャットで入力欄の上のバーかヘッダーの目覚まし時計から「ウェイクアップ」を開き、ウェイクアップの横にある時計をクリックすると時間を変更できます。",
          },
          ko: {
            title: "웨이크업 시간 바꾸기",
            body: "채팅에서 입력창 위 막대나 헤더의 알람 시계로 '웨이크업'을 연 다음, 웨이크업 옆의 시계를 눌러 시간을 바꾸세요.",
          },
          fr: {
            title: "Changez l'horaire d'un réveil",
            body: "Dans une discussion, ouvrez Réveils depuis le bandeau au-dessus de la zone de saisie ou le réveil dans l'en-tête, puis cliquez sur l'horloge à côté d'un réveil pour modifier son horaire.",
          },
          es: {
            title: "Cambia cuándo vuelve un recordatorio",
            body: "En un chat, abre Recordatorios desde la barra sobre el cuadro de texto o el despertador del encabezado, y haz clic en el reloj junto a un recordatorio para cambiar su horario.",
          },
          ru: {
            title: "Меняйте время напоминания",
            body: "В чате откройте «Напоминания» с полосы над полем ввода или по значку будильника в заголовке, затем нажмите на часы рядом с напоминанием, чтобы изменить время.",
          },
          "pt-BR": {
            title: "Altere quando uma retomada verifica de volta",
            body: "Em um chat, abra Retomadas na faixa acima da caixa de mensagem ou no ícone de despertador no cabeçalho e clique no relógio ao lado de uma retomada para mudar o horário.",
          },
          id: {
            title: "Ubah kapan wakeup memeriksa lagi",
            body: "Di chat, buka Wakeup dari strip di atas kotak pesan atau ikon jam alarm di header, lalu klik jam di samping wakeup untuk mengubah waktunya.",
          },
        },
      },
    ],
  },
  {
    version: "0.12.2",
    date: "2026-11-24",
    highlights: [
      {
        id: "quick-switch-agents",
        icon: Users,
        hero: QUICK_SWITCH_HERO,
        copy: {
          en: {
            title: "Pick your usual agent in one keystroke",
            body: "When you create an issue with an agent, your three most-used agents and squads sit next to Created by. Click one or press Alt/Option+1–3 to switch, or click the arrow beside them to search them all.",
          },
          "zh-Hans": {
            title: "一键切换常用智能体",
            body: "通过智能体创建任务时，「创建者」旁会列出你最常用的三个智能体或小队。点击或按 Alt/Option+1–3 即可切换，点旁边的箭头可以搜索全部。",
          },
          "zh-Hant": {
            title: "一鍵切換常用 AI 代理",
            body: "透過 AI 代理建立任務時，「建立者」旁會列出你最常用的三個 AI 代理或小隊。點選或按 Alt/Option+1–3 即可切換，點旁邊的箭頭可以搜尋全部。",
          },
          ja: {
            title: "よく使うエージェントをワンキーで選ぶ",
            body: "エージェントでタスクを作成するとき、「作成者」の横によく使うエージェントやスクワッドが 3 つ並びます。クリックするか Alt/Option+1–3 で切り替え、横の矢印からすべてを検索できます。",
          },
          ko: {
            title: "자주 쓰는 에이전트를 키 하나로 고르기",
            body: "에이전트로 태스크를 만들 때 '생성자' 옆에 자주 쓰는 에이전트와 스쿼드 3개가 표시됩니다. 클릭하거나 Alt/Option+1–3으로 전환하고, 옆의 화살표를 누르면 전체를 검색할 수 있습니다.",
          },
          fr: {
            title: "Choisissez votre agent habituel d'une touche",
            body: "Quand vous créez une tâche avec un agent, vos trois agents et squads les plus utilisés s'affichent à côté de Créé par. Cliquez sur l'un d'eux ou appuyez sur Alt/Option+1–3 pour changer, ou ouvrez la flèche à côté pour les chercher tous.",
          },
          es: {
            title: "Elige tu agente habitual con una tecla",
            body: "Al crear una tarea con un agente, tus tres agentes y squads más usados aparecen junto a Creado por. Haz clic en uno o pulsa Alt/Option+1–3 para cambiar, o abre la flecha de al lado para buscar entre todos.",
          },
          ru: {
            title: "Выбирайте привычного агента одной клавишей",
            body: "При создании задачи с агентом рядом с «Создано» появляются три агента и команды, которых вы выбираете чаще всего. Нажмите на нужного или Alt/Option+1–3, а стрелка рядом открывает поиск по всем.",
          },
          "pt-BR": {
            title: "Escolha seu agente habitual em uma tecla",
            body: "Ao criar uma tarefa com um agente, seus três agentes e squads mais usados aparecem ao lado de Criado por. Clique em um ou pressione Alt/Option+1–3 para alternar, ou clique na seta ao lado para pesquisar todos.",
          },
          id: {
            title: "Pilih agent favorit Anda dengan satu tombol",
            body: "Saat membuat issue dengan agent, tiga agent dan squad yang paling sering Anda pakai muncul di samping Created by. Klik salah satunya atau tekan Alt/Option+1–3 untuk beralih, atau klik panah di sebelahnya untuk mencari semuanya.",
          },
        },
      },
      {
        id: "squad-handoff-notifications",
        icon: BellOff,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=notifications` },
        copy: {
          en: {
            title: "Keep squad handoffs out of your Inbox",
            body: "In Settings → Notifications, turn off Include squad handoffs under Comments to stop the comments a squad's leader and agents pass work with. @mentions of you and runs that need attention still arrive.",
          },
          "zh-Hans": {
            title: "让小队内部交接不进收件箱",
            body: "在「设置 → 通知」的「评论」下关闭「包含小队内部交接」，小队队长和成员之间派活、回报的评论就不再通知你。@你的评论和需要关注的运行照常通知。",
          },
          "zh-Hant": {
            title: "讓小隊內部交接不進收件箱",
            body: "在「設定 → 通知」的「評論」下關閉「包含小隊內部交接」，小隊隊長和成員之間指派工作、回報的評論就不再通知你。@ 提及你的評論和需要關注的執行照常通知。",
          },
          ja: {
            title: "スクワッド内の引き継ぎをインボックスに入れない",
            body: "「設定 → 通知」の「コメント」で「スクワッド内の引き継ぎを含める」をオフにすると、スクワッドのリーダーとエージェントが作業を受け渡すコメントは通知されなくなります。自分への @メンションや確認が必要な実行は引き続き届きます。",
          },
          ko: {
            title: "스쿼드 내부 인계는 인박스에서 빼기",
            body: "'설정 → 알림'의 '댓글'에서 '스쿼드 내부 인계 포함'을 끄면 스쿼드 리더와 에이전트가 작업을 주고받는 댓글은 알림이 오지 않습니다. 나를 @멘션한 댓글과 확인이 필요한 실행은 계속 알림이 옵니다.",
          },
          fr: {
            title: "Gardez les passations de squad hors de la boîte de réception",
            body: "Dans Paramètres → Notifications, désactivez Inclure les passations de squad sous Commentaires pour ne plus recevoir les commentaires par lesquels le chef et les agents d'un squad se transmettent le travail. Les @mentions et les exécutions qui demandent votre attention arrivent toujours.",
          },
          es: {
            title: "Deja los traspasos del squad fuera de la bandeja de entrada",
            body: "En Ajustes → Notificaciones, desactiva Incluir traspasos del squad en Comentarios para dejar de recibir los comentarios con los que el líder y los agentes de un squad se pasan el trabajo. Las @menciones y las ejecuciones que requieren atención te siguen llegando.",
          },
          ru: {
            title: "Передачи внутри команды — не во «Входящие»",
            body: "В «Настройки → Уведомления» в разделе «Комментарии» отключите «Включать передачи внутри команды», и комментарии, которыми лидер и агенты команды передают друг другу работу, перестанут приходить. @упоминания и запуски, требующие внимания, по-прежнему приходят.",
          },
          "pt-BR": {
            title: "Mantenha repasses de squad fora da Caixa de entrada",
            body: "Em Configurações → Notificações, desative Incluir repasses de squad em Comentários para silenciar os comentários que o líder e os agentes de um squad usam para passar trabalho. @menções a você e execuções que precisam de atenção continuam chegando.",
          },
          id: {
            title: "Jauhkan handoff squad dari Inbox Anda",
            body: "Di Settings → Notifications, matikan Include squad handoffs di bagian Comments untuk berhenti menerima komentar yang dipakai leader dan agent squad untuk meneruskan pekerjaan. @mention untuk Anda dan run yang perlu perhatian tetap masuk.",
          },
        },
      },
      {
        id: "squad-usage",
        icon: Gauge,
        action: { kind: "route", to: (p) => p.usage() },
        copy: {
          en: {
            title: "See usage by squad",
            body: "On Analytics, pick a squad in the Attribution filter to scope every chart to it, or group the leaderboard and errors by squad. Expand a squad to see what each member spent.",
          },
          "zh-Hans": {
            title: "按小队查看用量",
            body: "在「统计」页的「归属」筛选里选一个小队，所有图表就只看它；也可以把排行榜和错误按小队分组。展开小队能看到每个成员的消耗。",
          },
          "zh-Hant": {
            title: "按小隊查看用量",
            body: "在「統計」頁的「歸屬」篩選裡選一個小隊，所有圖表就只看它；也可以把排行榜和錯誤按小隊分組。展開小隊能看到每個成員的消耗。",
          },
          ja: {
            title: "スクワッド別に使用量を確認",
            body: "「分析」ページの「帰属」フィルターでスクワッドを選ぶと、すべてのグラフがそのスクワッドに絞られます。ランキングとエラーもスクワッド別にまとめられ、スクワッドを展開するとメンバーごとの消費がわかります。",
          },
          ko: {
            title: "스쿼드별 사용량 보기",
            body: "'분석' 페이지의 '귀속' 필터에서 스쿼드를 고르면 모든 차트가 그 스쿼드 기준으로 바뀝니다. 순위와 오류도 스쿼드별로 묶을 수 있고, 스쿼드를 펼치면 멤버별 사용량을 볼 수 있습니다.",
          },
          fr: {
            title: "Consultez l'utilisation par squad",
            body: "Dans Statistiques, choisissez un squad dans le filtre Attribution pour limiter tous les graphiques à ce squad, ou regroupez le classement et les erreurs par squad. Dépliez un squad pour voir la part de chaque membre.",
          },
          es: {
            title: "Consulta el uso por squad",
            body: "En Analítica, elige un squad en el filtro Atribución para que todos los gráficos muestren solo ese squad, o agrupa la clasificación y los errores por squad. Despliega un squad para ver lo que gastó cada miembro.",
          },
          ru: {
            title: "Расход по командам",
            body: "В разделе «Аналитика» выберите команду в фильтре «Принадлежность», чтобы все графики показывали только её, или сгруппируйте рейтинг и ошибки по командам. Разверните команду, чтобы увидеть расход каждого участника.",
          },
          "pt-BR": {
            title: "Veja o uso por squad",
            body: "Em Análises, selecione um squad no filtro de Atribuição para escopar todos os gráficos, ou agrupe o ranking e os erros por squad. Expanda um squad para ver o consumo de cada membro.",
          },
          id: {
            title: "Lihat penggunaan per squad",
            body: "Di Analytics, pilih squad pada filter Attribution agar setiap grafik hanya menampilkan squad tersebut, atau kelompokkan leaderboard dan error per squad. Buka squad untuk melihat pengeluaran tiap anggota.",
          },
        },
      },
    ],
  },
  {
    version: "0.12.1",
    date: "2026-11-24",
    highlights: [
      {
        id: "inbox-triage",
        icon: Inbox,
        hero: INBOX_TRIAGE_HERO,
        action: { kind: "route", to: (p) => p.inbox() },
        copy: {
          en: {
            title: "Triage the Inbox from the keyboard",
            body: "On the Inbox page, press J and K to move to the next or previous notification without archiving, and U to mark the open one unread. Right-click a notification in the Work panel's Inbox to mark it unread, archive, or delete it.",
          },
          "zh-Hans": {
            title: "用键盘处理收件箱",
            body: "在收件箱页面按 J、K 切换到下一条或上一条通知，不会归档；按 U 把当前通知标为未读。在「工作」面板的收件箱里右键一条通知，可以标为未读、归档或删除。",
          },
          "zh-Hant": {
            title: "用鍵盤處理收件箱",
            body: "在收件箱頁面按 J、K 切換到下一則或上一則通知，不會歸檔；按 U 把目前的通知標為未讀。在「工作」面板的收件箱裡右鍵一則通知，可以標為未讀、歸檔或刪除。",
          },
          ja: {
            title: "キーボードでインボックスを整理",
            body: "インボックスページでは J と K でアーカイブせずに次や前の通知へ移動し、U で開いている通知を未読にできます。「作業」パネルのインボックスで通知を右クリックすると、未読にする、アーカイブ、削除を選べます。",
          },
          ko: {
            title: "키보드로 인박스 정리하기",
            body: "인박스 페이지에서 J와 K로 보관하지 않고 다음·이전 알림으로 이동하고, U로 열린 알림을 읽지 않음으로 표시합니다. '작업' 패널의 인박스에서 알림을 우클릭하면 읽지 않음으로 표시, 보관, 삭제할 수 있습니다.",
          },
          fr: {
            title: "Triez la boîte de réception au clavier",
            body: "Sur la page Boîte de réception, appuyez sur J et K pour passer à la notification suivante ou précédente sans archiver, et sur U pour marquer celle qui est ouverte comme non lue. Faites un clic droit sur une notification dans la boîte de réception du panneau Travail pour la marquer comme non lue, l'archiver ou la supprimer.",
          },
          es: {
            title: "Gestiona la bandeja de entrada con el teclado",
            body: "En la página de la bandeja de entrada, pulsa J y K para pasar a la notificación siguiente o anterior sin archivar, y U para marcar como no leída la que tienes abierta. Haz clic derecho en una notificación de la bandeja de entrada del panel Trabajo para marcarla como no leída, archivarla o eliminarla.",
          },
          ru: {
            title: "Разбирайте «Входящие» с клавиатуры",
            body: "На странице «Входящие» нажимайте J и K, чтобы перейти к следующему или предыдущему уведомлению без архивации, и U, чтобы отметить открытое уведомление непрочитанным. Щёлкните правой кнопкой по уведомлению во «Входящих» на панели «Работа», чтобы отметить его непрочитанным, архивировать или удалить.",
          },
          "pt-BR": {
            title: "Faça triagem da Caixa de entrada pelo teclado",
            body: "Na página da Caixa de entrada, pressione J e K para avançar ou voltar entre notificações sem arquivar, e U para marcar a aberta como não lida. Clique com o botão direito em uma notificação no painel Trabalho para marcar como não lida, arquivar ou excluir.",
          },
          id: {
            title: "Triase Inbox dari keyboard",
            body: "Di halaman Inbox, tekan J dan K untuk berpindah ke notifikasi berikutnya atau sebelumnya tanpa mengarsipkan, dan U untuk menandai notifikasi yang terbuka sebagai belum dibaca. Klik kanan notifikasi di Inbox pada panel Work untuk menandainya belum dibaca, mengarsipkan, atau menghapusnya.",
          },
        },
      },
    ],
  },
  {
    version: "0.12.0",
    date: "2026-11-23",
    highlights: [
      {
        id: "inbox-tabs",
        icon: Inbox,
        hero: INBOX_TABS_HERO,
        action: { kind: "route", to: (p) => p.inbox() },
        copy: {
          en: {
            title: "Handle every notification on the Inbox page",
            body: "Click a notification in the Work panel's Inbox and it opens on the Inbox page, with its actions in one bar. Switch between the Inbox, Snoozed, and Archived tabs at the top of the section; press E to archive and H to snooze.",
          },
          "zh-Hans": {
            title: "在收件箱页面处理所有通知",
            body: "在「工作」面板的收件箱里点一条通知，它会在收件箱页面打开，相关操作都在同一个操作栏里。分区顶部可切换「收件箱」「已延后」「已归档」三个页签；按 E 归档，按 H 延后。",
          },
          "zh-Hant": {
            title: "在收件箱頁面處理所有通知",
            body: "在「工作」面板的收件箱裡點一則通知，它會在收件箱頁面開啟，相關操作都在同一個操作列裡。分區頂部可切換「收件箱」「已延後」「已歸檔」三個頁籤；按 E 歸檔，按 H 延後。",
          },
          ja: {
            title: "すべての通知をインボックスページで処理",
            body: "「作業」パネルのインボックスで通知をクリックすると、インボックスページで開き、操作は 1 本のバーにまとまっています。セクション上部で「インボックス」「スヌーズ中」「アーカイブ済み」のタブを切り替えられ、E でアーカイブ、H でスヌーズします。",
          },
          ko: {
            title: "모든 알림을 인박스 페이지에서 처리하기",
            body: "'작업' 패널의 인박스에서 알림을 클릭하면 인박스 페이지에서 열리고, 관련 작업은 막대 하나에 모여 있습니다. 섹션 위쪽에서 '인박스', '미뤄둔 항목', '보관됨' 탭을 전환할 수 있으며, E로 보관하고 H로 미룹니다.",
          },
          fr: {
            title: "Traitez toutes les notifications sur la page Boîte de réception",
            body: "Cliquez sur une notification dans la boîte de réception du panneau Travail : elle s'ouvre sur la page Boîte de réception, avec ses actions réunies dans une seule barre. En haut de la section, passez d'un onglet à l'autre entre Boîte de réception, Reportés et Archivées ; appuyez sur E pour archiver et sur H pour reporter.",
          },
          es: {
            title: "Gestiona todas las notificaciones en la página de la bandeja de entrada",
            body: "Haz clic en una notificación de la bandeja de entrada del panel Trabajo y se abrirá en la página de la bandeja de entrada, con sus acciones en una sola barra. Arriba de la sección, cambia entre las pestañas Bandeja de entrada, Pospuestos y Archivado; pulsa E para archivar y H para posponer.",
          },
          ru: {
            title: "Все уведомления — на странице «Входящие»",
            body: "Нажмите на уведомление во «Входящих» на панели «Работа» — оно откроется на странице «Входящие», а все действия собраны в одной панели. Вверху раздела переключайтесь между вкладками «Входящие», «Отложенные» и «Архив»; E архивирует, H откладывает.",
          },
          "pt-BR": {
            title: "Resolva todas as notificações na Caixa de entrada",
            body: "Clique em uma notificação na Caixa de entrada do painel Trabalho para abri-la com todas as ações em uma única barra. Alterne entre as abas Caixa de entrada, Adiados e Arquivadas no topo; pressione E para arquivar e H para adiar.",
          },
          id: {
            title: "Tangani semua notifikasi di halaman Inbox",
            body: "Klik notifikasi di Inbox pada panel Work dan notifikasi itu terbuka di halaman Inbox, dengan semua aksinya dalam satu bar. Beralih antara tab Inbox, Snoozed, dan Archived di bagian atas; tekan E untuk mengarsipkan dan H untuk snooze.",
          },
        },
      },
      {
        id: "project-overview",
        icon: Target,
        hero: PROJECT_OVERVIEW_HERO,
        action: { kind: "route", to: (p) => p.projects() },
        copy: {
          en: {
            title: "See how a project is going",
            body: "Open a project: the Overview tab shows its description at full width, next to progress, a weekly trend, and the finish date the recent pace points to. The Activity tab lists what changed. Cancelled issues don't count toward progress.",
          },
          "zh-Hans": {
            title: "随时了解项目进展",
            body: "打开一个项目，「概览」页签会整宽显示项目说明，旁边是进度、每周趋势，以及按近期速度预计的完成日期。「活动」页签列出项目的变化。已取消的任务不计入进度。",
          },
          "zh-Hant": {
            title: "隨時掌握專案進展",
            body: "打開一個專案，「概覽」頁籤會整寬顯示專案說明，旁邊是進度、每週趨勢，以及按近期速度預計的完成日期。「活動」頁籤列出專案的變化。已取消的任務不計入進度。",
          },
          ja: {
            title: "プロジェクトの進み具合をひと目で",
            body: "プロジェクトを開くと、「概要」タブに説明が全幅で表示され、横に進捗、週ごとの推移、最近のペースから見込まれる完了日が並びます。「アクティビティ」タブでは変更履歴を確認できます。キャンセルしたタスクは進捗に含まれません。",
          },
          ko: {
            title: "프로젝트 진행 상황 한눈에 보기",
            body: "프로젝트를 열면 '개요' 탭에 설명이 전체 너비로 표시되고, 옆에 진행률, 주간 추이, 최근 속도로 예상한 완료일이 함께 보입니다. '활동' 탭에서는 변경 내역을 볼 수 있습니다. 취소된 태스크는 진행률에 포함되지 않습니다.",
          },
          fr: {
            title: "Suivez l'avancement d'un projet",
            body: "Ouvrez un projet : l'onglet Aperçu affiche sa description en pleine largeur, à côté de l'avancement, de la tendance hebdomadaire et de la date de fin prévue au rythme récent. L'onglet Activité liste les changements. Les tâches annulées ne comptent pas dans l'avancement.",
          },
          es: {
            title: "Consulta cómo va un proyecto",
            body: "Abre un proyecto: la pestaña Resumen muestra su descripción a todo el ancho, junto al progreso, la tendencia semanal y la fecha de fin que marca el ritmo reciente. La pestaña Actividad muestra los cambios. Las tareas canceladas no cuentan en el progreso.",
          },
          ru: {
            title: "Следите за ходом проекта",
            body: "Откройте проект: на вкладке «Обзор» описание занимает всю ширину, а рядом — прогресс, недельный тренд и дата завершения в текущем темпе. Вкладка «Активность» показывает изменения. Отменённые задачи в прогресс не входят.",
          },
          "pt-BR": {
            title: "Acompanhe o andamento de um projeto",
            body: "Abra um projeto: a aba Visão geral exibe a descrição em largura total, ao lado do progresso, da tendência semanal e da previsão de término pelo ritmo recente. A aba Atividade lista o que mudou. Tarefas canceladas não entram no cálculo do progresso.",
          },
          id: {
            title: "Lihat perkembangan sebuah project",
            body: "Buka project: tab Overview menampilkan deskripsinya selebar penuh, di samping progres, tren mingguan, dan tanggal selesai yang diperkirakan dari laju terbaru. Tab Activity mencantumkan apa saja yang berubah. Issue yang dibatalkan tidak dihitung dalam progres.",
          },
        },
      },
      {
        id: "editor-live-blocks",
        icon: CodeXml,
        copy: {
          en: {
            title: "Preview HTML and Mermaid while you edit",
            body: "In an issue description you're editing, start a code block with ```html or ```mermaid and the preview renders in place. Click its title bar to add or rename the title, and press Enter on the selected block to edit the source.",
          },
          "zh-Hans": {
            title: "编辑时直接预览 HTML 和 Mermaid",
            body: "编辑任务描述时，用 ```html 或 ```mermaid 开始一个代码块，预览会直接显示在原位。点标题栏可添加或重命名标题；选中代码块后按 Enter 即可编辑源码。",
          },
          "zh-Hant": {
            title: "編輯時直接預覽 HTML 和 Mermaid",
            body: "編輯任務描述時，用 ```html 或 ```mermaid 開始一個程式碼區塊，預覽會直接顯示在原位。點標題列可新增或重新命名標題；選取區塊後按 Enter 即可編輯原始碼。",
          },
          ja: {
            title: "編集中に HTML と Mermaid をプレビュー",
            body: "タスクの説明を編集中に ```html または ```mermaid でコードブロックを始めると、その場でプレビューが表示されます。タイトルバーをクリックしてタイトルを追加・変更でき、ブロックを選択して Enter を押すとソースを編集できます。",
          },
          ko: {
            title: "편집하면서 HTML과 Mermaid 미리 보기",
            body: "태스크 설명을 편집할 때 ```html 또는 ```mermaid로 코드 블록을 시작하면 그 자리에서 미리 보기가 표시됩니다. 제목 막대를 클릭해 제목을 추가하거나 바꿀 수 있고, 블록을 선택한 뒤 Enter를 누르면 소스를 편집합니다.",
          },
          fr: {
            title: "Prévisualisez HTML et Mermaid pendant l'édition",
            body: "Dans la description d'une tâche en cours d'édition, commencez un bloc de code par ```html ou ```mermaid : l'aperçu s'affiche sur place. Cliquez sur sa barre de titre pour ajouter ou renommer le titre, et appuyez sur Entrée sur le bloc sélectionné pour modifier la source.",
          },
          es: {
            title: "Previsualiza HTML y Mermaid mientras editas",
            body: "Al editar la descripción de una tarea, empieza un bloque de código con ```html o ```mermaid y la vista previa aparece en su sitio. Haz clic en la barra de título para añadir o cambiar el título, y pulsa Intro sobre el bloque seleccionado para editar el código.",
          },
          ru: {
            title: "Предпросмотр HTML и Mermaid прямо при редактировании",
            body: "При редактировании описания задачи начните блок кода с ```html или ```mermaid — предпросмотр появится на месте. Нажмите на строку заголовка, чтобы добавить или переименовать заголовок, а Enter на выделенном блоке откроет исходный код.",
          },
          "pt-BR": {
            title: "Visualize HTML e Mermaid enquanto edita",
            body: "Ao editar a descrição de uma tarefa, inicie um bloco de código com ```html ou ```mermaid para renderizar a prévia no local. Clique na barra de título para adicionar ou renomear o título e pressione Enter no bloco selecionado para editar o código-fonte.",
          },
          id: {
            title: "Pratinjau HTML dan Mermaid saat mengedit",
            body: "Di deskripsi issue yang sedang Anda edit, mulai blok kode dengan ```html atau ```mermaid dan pratinjau akan dirender langsung di tempat. Klik title bar-nya untuk menambah atau mengganti judul, dan tekan Enter pada blok yang dipilih untuk mengedit sumbernya.",
          },
        },
      },
    ],
  },
  {
    version: "0.11.0",
    date: "2026-11-18",
    highlights: [
      {
        id: "chat-wakeups",
        icon: AlarmClock,
        hero: CHAT_WAKEUP_HERO,
        action: { kind: "route", to: (p) => p.chat() },
        copy: {
          en: {
            title: "Agents come back to report in chat",
            body: "Ask an agent in chat to tell you when an issue is done or a PR merges, and it reports back in the same conversation; it also follows up when it asks someone else for you. The strip above the message box shows what it's waiting for.",
          },
          "zh-Hans": {
            title: "智能体会回到聊天里汇报",
            body: "在聊天中让智能体在任务完成或 PR 合并时告诉你，它会回到同一个对话里汇报；替你找人要答复或评审时，它也会自动跟进。输入框上方的提示条会显示它正在等什么。",
          },
          "zh-Hant": {
            title: "AI 代理會回到聊天裡匯報",
            body: "在聊天中請 AI 代理在任務完成或 PR 合併時告訴你，它會回到同一個對話裡匯報；替你找人要答覆或審查時，它也會自動跟進。輸入框上方的提示列會顯示它正在等什麼。",
          },
          ja: {
            title: "エージェントがチャットに戻って報告",
            body: "チャットでエージェントに、タスクの完了や PR のマージを知らせるよう頼むと、同じ会話に戻って報告します。あなたの代わりに誰かへ回答やレビューを頼んだときも自動でフォローし、待っている内容は入力欄の上のバーに表示されます。",
          },
          ko: {
            title: "에이전트가 채팅으로 돌아와 알려 주기",
            body: "채팅에서 에이전트에게 태스크가 끝나거나 PR이 머지되면 알려 달라고 하면, 같은 대화로 돌아와 알려 줍니다. 나 대신 다른 사람에게 답변이나 리뷰를 요청할 때도 알아서 후속 확인하며, 기다리는 내용은 입력창 위 막대에 표시됩니다.",
          },
          fr: {
            title: "Les agents reviennent faire le point dans la discussion",
            body: "Dans une discussion, demandez à un agent de vous prévenir quand une tâche est terminée ou qu'une PR est fusionnée : il revient faire le point dans la même conversation. Il assure aussi le suivi quand il sollicite quelqu'un pour vous, et le bandeau au-dessus de la zone de saisie montre ce qu'il attend.",
          },
          es: {
            title: "Los agentes vuelven al chat para informar",
            body: "Pide a un agente en el chat que te avise cuando una tarea termine o se fusione un PR, y volverá a informar en la misma conversación; también hace seguimiento cuando consulta a otra persona por ti. La barra sobre el cuadro de texto muestra qué está esperando.",
          },
          ru: {
            title: "Агенты возвращаются с отчётом в чат",
            body: "Попросите агента в чате сообщить, когда задача завершится или PR будет слит, — он отчитается в том же диалоге и напомнит о себе, если ждёт ответа от коллеги. Полоса над полем ввода показывает, чего именно он ждёт.",
          },
          "pt-BR": {
            title: "Agentes voltam para avisar no chat",
            body: "Peça a um agente no chat para avisar quando uma tarefa terminar ou um PR for mesclado, e ele retorna na mesma conversa; ele também acompanha quando pergunta algo a outra pessoa por você. A faixa acima da caixa de mensagem mostra o que ele está aguardando.",
          },
          id: {
            title: "Agent kembali melapor di chat",
            body: "Minta agent di chat untuk memberi tahu Anda saat issue selesai atau PR di-merge, dan agent akan melapor di percakapan yang sama; agent juga menindaklanjuti saat meminta sesuatu pada orang lain untuk Anda. Strip di atas kotak pesan menunjukkan apa yang sedang ditunggu.",
          },
        },
      },
      {
        id: "chat-steering",
        icon: MessageSquarePlus,
        hero: CHAT_STEERING_HERO,
        action: { kind: "route", to: (p) => p.chat() },
        copy: {
          en: {
            title: "Add to a reply while it's running",
            body: "While an agent replies in chat, keep typing and send: when the box says Add to current run, your message joins that reply without stopping it. With an attachment, among other cases, it says Start after this run and waits for the next turn.",
          },
          "zh-Hans": {
            title: "在回复进行中补充要求",
            body: "智能体在聊天中回复时，可以继续输入并发送：输入框显示「插话到当前运行」时，消息会并入这次回复，不会打断它。带附件等情况会显示「本轮结束后开始」，消息会等到下一轮再处理。",
          },
          "zh-Hant": {
            title: "在回覆進行中補充要求",
            body: "AI 代理在聊天中回覆時，可以繼續輸入並送出：輸入框顯示「插話到當前執行」時，訊息會併入這次回覆，不會打斷它。帶附件等情況會顯示「本輪結束後開始」，訊息會等到下一輪再處理。",
          },
          ja: {
            title: "返信の途中で指示を追加",
            body: "チャットでエージェントが返信している間も入力して送信でき、入力欄に「現在の実行に追加」と出ていれば、返信を止めずにその返信に加わります。添付ファイルがある場合などは「この実行の後に開始」と表示され、次のターンで処理されます。",
          },
          ko: {
            title: "답변 도중에 지시 추가하기",
            body: "에이전트가 채팅에서 답하는 동안에도 입력해 보낼 수 있으며, 입력창에 '현재 실행에 추가'가 보이면 답변을 멈추지 않고 그 답변에 반영됩니다. 첨부 파일이 있을 때처럼 '이번 실행 후 시작'이 보이면 다음 차례에 처리됩니다.",
          },
          fr: {
            title: "Complétez une réponse en cours",
            body: "Pendant qu'un agent répond dans une discussion, continuez à écrire et envoyez : si la zone de saisie indique Ajouter à l'exécution en cours, votre message rejoint cette réponse sans l'interrompre. Avec une pièce jointe, entre autres, elle indique Démarrer après cette exécution et le message attend le tour suivant.",
          },
          es: {
            title: "Añade indicaciones mientras responde",
            body: "Mientras un agente responde en el chat, sigue escribiendo y envía: si el cuadro indica Añadir a la ejecución actual, tu mensaje se suma sin detenerla. Con un archivo adjunto, entre otros casos, indica Empezar tras esta ejecución y espera al siguiente turno.",
          },
          ru: {
            title: "Дополняйте ответ прямо во время выполнения",
            body: "Пока агент отвечает в чате, просто напишите и отправьте сообщение: если поле показывает «Добавить в текущий запуск», оно вольётся в ответ без его остановки. С вложением или в иных случаях оно начнётся в следующем запуске.",
          },
          "pt-BR": {
            title: "Complemente uma resposta enquanto ela roda",
            body: "Enquanto um agente responde no chat, continue digitando e envie: quando a caixa mostrar Adicionar à execução atual, sua mensagem entra na resposta sem interrompê-la. Com anexos e outros casos, ela mostra Iniciar após esta execução e aguarda o próximo turno.",
          },
          id: {
            title: "Tambahkan ke balasan yang sedang berjalan",
            body: "Saat agent membalas di chat, Anda bisa terus mengetik dan mengirim: ketika kotak bertuliskan Add to current run, pesan Anda bergabung ke balasan itu tanpa menghentikannya. Dengan lampiran, di antara kasus lain, tertulis Start after this run dan pesan menunggu giliran berikutnya.",
          },
        },
      },
      {
        id: "weixin-channel",
        icon: WeChat,
        hero: WEIXIN_HERO,
        action: { kind: "route", to: (p) => p.agents() },
        copy: {
          en: {
            title: "Chat with an agent from WeChat",
            body: "Open an agent you own, choose Add messaging channel under Messaging, pick WeChat, and scan the QR code with your own WeChat. Then message the bot privately in WeChat; replies and files come back there.",
          },
          "zh-Hans": {
            title: "在微信里和智能体对话",
            body: "打开你拥有的智能体，在「消息渠道」中选择「添加消息渠道」→「微信」，用你自己的微信扫码。之后在微信里私聊这个机器人，回复和文件都会发回微信。",
          },
          "zh-Hant": {
            title: "在微信裡和 AI 代理對話",
            body: "打開你擁有的 AI 代理，在「訊息渠道」中選擇「新增訊息管道」→「微信」，用你自己的微信掃碼。之後在微信裡私訊這個機器人，回覆和檔案都會傳回微信。",
          },
          ja: {
            title: "WeChat からエージェントと話す",
            body: "自分のエージェントを開き、「メッセージング」で「メッセージチャネルを追加」→「WeChat」を選び、自分の WeChat で QR コードをスキャンします。あとは WeChat でボットに個別メッセージを送ると、返信やファイルも WeChat に届きます。",
          },
          ko: {
            title: "WeChat에서 에이전트와 대화하기",
            body: "내가 소유한 에이전트를 열고 '메신저'에서 '메시지 채널 추가' → 'WeChat'을 고른 뒤, 내 WeChat으로 QR 코드를 스캔하세요. 이후 WeChat에서 봇에게 개인 메시지를 보내면 답변과 파일도 WeChat으로 돌아옵니다.",
          },
          fr: {
            title: "Discutez avec un agent depuis WeChat",
            body: "Ouvrez un agent dont vous êtes propriétaire, choisissez Ajouter un canal de messagerie sous Messagerie, puis WeChat, et scannez le code QR avec votre propre compte WeChat. Écrivez ensuite au bot en privé dans WeChat : les réponses et les fichiers y reviennent.",
          },
          es: {
            title: "Chatea con un agente desde WeChat",
            body: "Abre un agente propio, elige Añadir canal de mensajería en Mensajería, selecciona WeChat y escanea el código QR con tu cuenta. Luego escribe al bot en privado; las respuestas y archivos volverán allí.",
          },
          ru: {
            title: "Общайтесь с агентом через WeChat",
            body: "Откройте своего агента, выберите «Добавить канал сообщений» в разделе «Сообщения», укажите WeChat и отсканируйте QR-код. После этого пишите боту в личные сообщения — ответы и файлы придут туда же.",
          },
          "pt-BR": {
            title: "Converse com um agente pelo WeChat",
            body: "Abra um agente seu, clique em Adicionar canal de mensagens em Mensagens, escolha WeChat e escaneie o QR code com seu WeChat. Depois, envie mensagens privadas ao bot no WeChat; respostas e arquivos voltam por lá.",
          },
          id: {
            title: "Chat dengan agent dari WeChat",
            body: "Buka agent milik Anda, pilih Add messaging channel di bawah Messaging, pilih WeChat, lalu pindai kode QR dengan WeChat Anda sendiri. Setelah itu kirim pesan pribadi ke bot di WeChat; balasan dan file akan kembali ke sana.",
          },
        },
      },
      {
        id: "project-folders",
        icon: Folder,
        hero: PROJECT_FOLDERS_HERO,
        action: { kind: "route", to: (p) => p.projects() },
        copy: {
          en: {
            title: "Organize projects into folders",
            body: "In the sidebar, click + next to Projects and choose New folder, then drag projects into it or pick Move to folder from a project's menu. On Projects, open Display settings to group by folder.",
          },
          "zh-Hans": {
            title: "用文件夹整理项目",
            body: "在侧栏「项目」旁点「+」→「新建文件夹」，再把项目拖进去，或在项目菜单里选「移动到文件夹」。在「项目」页打开「显示设置」，还可以按文件夹分组。",
          },
          "zh-Hant": {
            title: "用資料夾整理專案",
            body: "在側欄「專案」旁點「+」→「新增資料夾」，再把專案拖進去，或在專案選單裡選「移動到資料夾」。在「專案」頁打開「顯示設定」，還可以按資料夾分組。",
          },
          ja: {
            title: "フォルダでプロジェクトを整理",
            body: "サイドバーの「プロジェクト」横の「+」から「新しいフォルダ」を選び、プロジェクトをドラッグして入れるか、プロジェクトのメニューで「フォルダに移動」を選びます。「プロジェクト」ページの「表示設定」では、フォルダごとにグループ化もできます。",
          },
          ko: {
            title: "폴더로 프로젝트 정리하기",
            body: "사이드바의 '프로젝트' 옆 '+'에서 '새 폴더'를 고른 뒤, 프로젝트를 끌어다 넣거나 프로젝트 메뉴에서 '폴더로 이동'을 고르세요. '프로젝트' 페이지의 '표시 설정'에서 폴더별로 그룹화할 수도 있습니다.",
          },
          fr: {
            title: "Rangez vos projets dans des dossiers",
            body: "Dans la barre latérale, cliquez sur + à côté de Projets puis sur Nouveau dossier, et glissez-y des projets ou choisissez Déplacer vers un dossier dans le menu d'un projet. Dans Projets, ouvrez Affichage pour regrouper par dossier.",
          },
          es: {
            title: "Organiza proyectos en carpetas",
            body: "En la barra lateral, haz clic en + junto a Proyectos y elige Nueva carpeta; luego arrastra proyectos o usa Mover a carpeta desde su menú. En Proyectos, abre Mostrar para agrupar por carpeta.",
          },
          ru: {
            title: "Организуйте проекты в папки",
            body: "На боковой панели нажмите + рядом с «Проекты» и выберите «Новая папка», затем перетащите туда проекты или выберите «Переместить в папку» в меню проекта. В настройках отображения можно сгруппировать проекты по папкам.",
          },
          "pt-BR": {
            title: "Organize projetos em pastas",
            body: "Na barra lateral, clique em + ao lado de Projetos e escolha Nova pasta; depois arraste projetos para dentro ou use Mover para pasta no menu do projeto. Em Projetos, abra Exibição para agrupar por pasta.",
          },
          id: {
            title: "Atur project ke dalam folder",
            body: "Di sidebar, klik + di samping Projects dan pilih New folder, lalu seret project ke dalamnya atau pilih Move to folder dari menu project. Di Projects, buka Display settings untuk mengelompokkan berdasarkan folder.",
          },
        },
      },
    ],
  },
  {
    version: "0.10.0",
    date: "2026-11-16",
    highlights: [
      {
        id: "inbox-snooze",
        icon: AlarmClock,
        hero: SNOOZE_HERO,
        action: { kind: "route", to: (p) => p.inbox() },
        copy: {
          en: {
            title: "Snooze a notification until later",
            body: "Your Inbox now sits at the top of the Work panel. Hover a notification and click the clock, or press H on an open issue, to pick when it comes back; until then it waits in the Snoozed view.",
          },
          "zh-Hans": {
            title: "把通知延后处理",
            body: "收件箱现在位于「工作」面板顶部。悬停一条通知并点闹钟按钮，或在打开的任务上按 H，选好它回来的时间；在那之前，它会待在「已延后」视图里。",
          },
          "zh-Hant": {
            title: "把通知延後處理",
            body: "收件箱現在位於「工作」面板頂部。將游標移到一則通知上並點鬧鐘按鈕，或在開啟的任務上按 H，選好它回來的時間；在那之前，它會待在「已延後」檢視裡。",
          },
          ja: {
            title: "通知をあとで処理する",
            body: "インボックスは「作業」パネルの一番上に移りました。通知にカーソルを合わせて時計ボタンを押すか、開いているタスクで H を押して、戻ってくる時間を選びます。それまでは「スヌーズ中」ビューで待機します。",
          },
          ko: {
            title: "알림을 나중으로 미루기",
            body: "인박스가 이제 '작업' 패널 맨 위에 있습니다. 알림에 마우스를 올려 시계 버튼을 누르거나 열린 태스크에서 H를 눌러 다시 알릴 시간을 고르세요. 그때까지는 '미뤄둔 항목' 보기에 있습니다.",
          },
          fr: {
            title: "Reportez une notification à plus tard",
            body: "La boîte de réception est désormais en haut du panneau Travail. Survolez une notification et cliquez sur l'horloge, ou appuyez sur H dans une tâche ouverte, pour choisir quand elle revient ; d'ici là, elle attend dans la vue Reportés.",
          },
          es: {
            title: "Pospón notificaciones para más tarde",
            body: "Tu bandeja de entrada ahora aparece arriba del panel Trabajo. Pasa el cursor por una notificación y haz clic en el reloj, o pulsa H en una tarea abierta, para elegir cuándo volverá.",
          },
          ru: {
            title: "Откладывайте уведомления на потом",
            body: "Входящие теперь находятся в верхней части панели «Работа». Наведите на уведомление и нажмите на часы — или нажмите H в открытой задаче — чтобы выбрать время возврата; до тех пор оно ждёт в разделе «Отложенные».",
          },
          "pt-BR": {
            title: "Adie uma notificação para depois",
            body: "Sua Caixa de entrada agora fica no topo do painel Trabalho. Passe o mouse sobre uma notificação e clique no relógio, ou pressione H em uma tarefa aberta, para escolher quando ela volta; até lá ela fica em Adiados.",
          },
          id: {
            title: "Tunda notifikasi sampai nanti",
            body: "Inbox Anda kini berada di bagian atas panel Work. Arahkan kursor ke notifikasi lalu klik ikon jam, atau tekan H pada issue yang terbuka, untuk memilih kapan notifikasi muncul lagi; sampai saat itu notifikasi menunggu di tampilan Snoozed.",
          },
        },
      },
      {
        id: "desktop-voice-input",
        icon: Mic,
        hero: VOICE_HERO,
        copy: {
          en: {
            title: "Dictate instead of typing on desktop",
            body: "In the desktop app, turn on Settings → Voice input, then tap the mic in chat, a comment, or a reply to dictate, or hold it while you talk. The first time, pick a speech model to download; audio is transcribed on your computer.",
          },
          "zh-Hans": {
            title: "在桌面端用语音代替打字",
            body: "在桌面端打开「设置 → 语音输入」，然后在聊天、评论或回复的输入框里点麦克风开始听写，也可以按住麦克风说话。第一次使用时选一个语音模型下载，录音只在你的电脑上转写。",
          },
          "zh-Hant": {
            title: "在桌面端用語音代替打字",
            body: "在桌面端打開「設定 → 語音輸入」，然後在聊天、留言或回覆的輸入框裡點麥克風開始聽寫，也可以按住麥克風說話。第一次使用時選一個語音模型下載，錄音只在你的電腦上轉寫。",
          },
          ja: {
            title: "デスクトップでは入力の代わりに話す",
            body: "デスクトップアプリで「設定 → 音声入力」をオンにし、チャット、コメント、返信の入力欄でマイクを押すと音声入力が始まります。押し続けながら話すこともできます。初回は音声モデルを選んでダウンロードし、音声はこのコンピューター上で文字に変換されます。",
          },
          ko: {
            title: "데스크톱에서 타이핑 대신 말하기",
            body: "데스크톱 앱에서 '설정 → 음성 입력'을 켠 뒤 채팅, 댓글, 답글 입력창의 마이크를 눌러 받아쓰거나 누른 채로 말하세요. 처음에는 음성 모델을 골라 내려받으며, 음성은 이 컴퓨터에서 텍스트로 바뀝니다.",
          },
          fr: {
            title: "Dictez au lieu de taper dans l'app de bureau",
            body: "Dans l'app de bureau, activez Paramètres → Saisie vocale, puis cliquez sur le micro d'une discussion, d'un commentaire ou d'une réponse pour dicter, ou maintenez-le pendant que vous parlez. La première fois, choisissez un modèle vocal à télécharger ; l'audio est transcrit sur votre ordinateur.",
          },
          es: {
            title: "Dicta en lugar de escribir en escritorio",
            body: "En la app de escritorio, activa Ajustes → Entrada de voz y toca el micrófono en el chat o en un comentario para dictar, o mantenlo pulsado mientras hablas. La primera vez elige un modelo de voz; la transcripción ocurre en tu equipo.",
          },
          ru: {
            title: "Диктуйте вместо набора текста в десктопе",
            body: "В десктопном приложении включите «Настройки → Голосовой ввод» и нажмите на микрофон в чате или комментарии (или удерживайте его во время речи). При первом запуске выберите модель — распознавание выполняется локально.",
          },
          "pt-BR": {
            title: "Dite em vez de digitar no app desktop",
            body: "No app desktop, ative Configurações → Entrada por voz e toque no microfone no chat, em um comentário ou em uma resposta para ditar, ou mantenha pressionado enquanto fala. Na primeira vez, baixe um modelo de fala; o áudio é transcrito no seu computador.",
          },
          id: {
            title: "Dikte alih-alih mengetik di desktop",
            body: "Di aplikasi desktop, aktifkan Settings → Voice input, lalu ketuk mikrofon di chat, komentar, atau balasan untuk mendikte, atau tahan saat Anda berbicara. Pertama kali, pilih model suara untuk diunduh; audio ditranskripsi di komputer Anda.",
          },
        },
      },
      {
        id: "project-board-archive",
        icon: FolderKanban,
        action: { kind: "route", to: (p) => p.projects() },
        copy: {
          en: {
            title: "Plan projects on a board, and archive finished ones",
            body: "On Projects, open Display settings to switch to Board or group by status, priority, or lead, and search from the header. Archive a project from its menu to hide it, and restore it any time from Archived projects.",
          },
          "zh-Hans": {
            title: "用看板管理项目，并归档已完成的项目",
            body: "在「项目」页打开「显示设置」，可以切换到看板，或按状态、优先级、负责人分组，也可以在页头搜索。在项目菜单里选「归档」即可把它隐藏，之后随时可以在「已归档的项目」里恢复。",
          },
          "zh-Hant": {
            title: "用看板管理專案，並歸檔已完成的專案",
            body: "在「專案」頁打開「顯示設定」，可以切換到看板，或按狀態、優先順序、負責人分組，也可以在頁首搜尋。在專案選單裡選「歸檔」即可把它隱藏，之後隨時可以在「已歸檔的專案」裡還原。",
          },
          ja: {
            title: "プロジェクトをボードで管理し、終わったものはアーカイブ",
            body: "「プロジェクト」ページで「表示設定」を開くと、ボードに切り替えたり、ステータス、優先度、リードでグループ化したりでき、ヘッダーから検索もできます。プロジェクトのメニューから「アーカイブ」を選ぶと非表示になり、「アーカイブ済みのプロジェクト」からいつでも復元できます。",
          },
          ko: {
            title: "보드로 프로젝트를 관리하고 끝난 프로젝트는 보관하기",
            body: "'프로젝트' 페이지에서 '표시 설정'을 열어 보드로 바꾸거나 상태, 우선순위, 리드별로 그룹화하고, 헤더에서 검색할 수 있습니다. 프로젝트 메뉴에서 '보관'을 고르면 숨겨지고, '보관된 프로젝트'에서 언제든 복원할 수 있습니다.",
          },
          fr: {
            title: "Organisez vos projets en tableau et archivez ceux qui sont terminés",
            body: "Dans Projets, ouvrez Affichage pour passer en Tableau ou regrouper par statut, priorité ou responsable, et cherchez depuis l'en-tête. Archivez un projet depuis son menu pour le masquer, et restaurez-le à tout moment depuis Projets archivés.",
          },
          es: {
            title: "Planifica proyectos en tablero y archiva los terminados",
            body: "En Proyectos, abre Mostrar para cambiar a Tablero o agrupar por estado, prioridad o responsable, y busca desde la cabecera. Archiva un proyecto desde su menú para ocultarlo y restáuralo cuando quieras desde Proyectos archivados.",
          },
          ru: {
            title: "Планируйте проекты на доске и архивируйте завершённые",
            body: "В разделе «Проекты» переключитесь на доску или сгруппируйте по статусу, приоритету или руководителю. Завершённый проект можно скрыть через архив и в любой момент восстановить из архивных проектов.",
          },
          "pt-BR": {
            title: "Planeje projetos em quadro e arquive os concluídos",
            body: "Em Projetos, abra Exibição para mudar para Quadro ou agrupar por status, prioridade ou responsável, e pesquise pelo cabeçalho. Arquive um projeto pelo menu para ocultá-lo e restaure quando quiser em Projetos arquivados.",
          },
          id: {
            title: "Rencanakan project di board, dan arsipkan yang sudah selesai",
            body: "Di Projects, buka Display settings untuk beralih ke Board atau mengelompokkan berdasarkan status, prioritas, atau lead, dan cari dari header. Arsipkan project dari menunya untuk menyembunyikannya, dan pulihkan kapan saja dari Archived projects.",
          },
        },
      },
      {
        id: "quieter-others-issues",
        icon: BellOff,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=notifications` },
        copy: {
          en: {
            title: "Hear less from other people's issues",
            body: "At the top of someone else's issue, click Unsubscribe & archive or press Shift+E to stop its updates in one step. Their issues now send only key updates; to get everything, set Other people's issues to All activity in Settings → Notifications.",
          },
          "zh-Hans": {
            title: "少收一些别人任务的通知",
            body: "在别人的任务顶部点「取消订阅并归档」，或按 Shift+E，一步停掉它的更新。别人的任务现在默认只通知关键更新；想收到全部，可在「设置 → 通知」把「别人的任务」改为「全部动态」。",
          },
          "zh-Hant": {
            title: "少收一些別人任務的通知",
            body: "在別人的任務頂部點「取消訂閱並歸檔」，或按 Shift+E，一步停掉它的更新。別人的任務現在預設只通知關鍵更新；想收到全部，可在「設定 → 通知」把「別人的任務」改為「全部動態」。",
          },
          ja: {
            title: "他の人のタスクの通知を減らす",
            body: "他の人のタスクの上部で「購読解除してアーカイブ」を押すか Shift+E を押すと、更新をまとめて止められます。他の人のタスクは重要な更新だけが届くようになりました。すべて受け取るには「設定 → 通知」で「他の人のタスク」を「すべてのアクティビティ」にします。",
          },
          ko: {
            title: "다른 사람의 태스크 알림 줄이기",
            body: "다른 사람의 태스크 상단에서 '구독 해제 후 보관'을 누르거나 Shift+E를 누르면 업데이트를 한 번에 끌 수 있습니다. 다른 사람의 태스크는 이제 주요 업데이트만 알립니다. 모두 받으려면 '설정 → 알림'에서 '다른 사람의 태스크'를 '모든 활동'으로 바꾸세요.",
          },
          fr: {
            title: "Moins de bruit venant des tâches des autres",
            body: "En haut de la tâche d'une autre personne, cliquez sur Se désabonner et archiver ou appuyez sur Maj+E pour couper ses mises à jour en une fois. Les tâches des autres n'envoient plus que les mises à jour clés ; pour tout recevoir, réglez Tâches des autres sur Toute l'activité dans Paramètres → Notifications.",
          },
          es: {
            title: "Recibe menos ruido de tareas ajenas",
            body: "En la parte superior de una tarea ajena, haz clic en Darse de baja y archivar o pulsa Shift+E para silenciarla en un paso. Ahora solo envían novedades clave; puedes cambiarlo en Ajustes → Notificaciones.",
          },
          ru: {
            title: "Меньше шума от чужих задач",
            body: "Вверху чужой задачи нажмите «Отписаться и архивировать» или Shift+E, чтобы отключить уведомления в один клик. По умолчанию приходят только ключевые обновления — режим меняется в «Настройки → Уведомления».",
          },
          "pt-BR": {
            title: "Receba menos ruído de tarefas de outras pessoas",
            body: "No topo da tarefa de outra pessoa, clique em Deixar de seguir e arquivar ou pressione Shift+E para parar as atualizações de uma vez. Essas tarefas agora enviam só atualizações principais; para receber tudo, defina Tarefas de outras pessoas como Toda a atividade em Configurações → Notificações.",
          },
          id: {
            title: "Kurangi gangguan dari issue orang lain",
            body: "Di bagian atas issue milik orang lain, klik Unsubscribe & archive atau tekan Shift+E untuk menghentikan pembaruannya sekaligus. Issue mereka kini hanya mengirim pembaruan penting; untuk menerima semuanya, atur Other people's issues ke All activity di Settings → Notifications.",
          },
        },
      },
      {
        id: "batch-edit",
        icon: ListChecks,
        action: { kind: "route", to: (p) => p.issues() },
        copy: {
          en: {
            title: "Edit many issues at once",
            body: "Select issues in a list, then use the bar at the bottom to change labels, project, or due date; More actions covers start date, parent, and custom properties. If some are skipped, click Select only these to fix and retry them.",
          },
          "zh-Hans": {
            title: "一次修改多个任务",
            body: "在列表里选中多个任务，用底部的操作栏修改标签、项目或截止日期；开始日期、父任务和自定义属性在「更多操作」里。有任务被跳过时，点「只选中这些」单独处理它们。",
          },
          "zh-Hant": {
            title: "一次修改多個任務",
            body: "在列表裡選取多個任務，用底部的操作列修改標籤、專案或截止日期；開始日期、父任務和自訂屬性在「更多操作」裡。有任務被略過時，點「只選取這些」單獨處理它們。",
          },
          ja: {
            title: "複数のタスクをまとめて編集",
            body: "リストでタスクを複数選び、下部のバーでラベル、プロジェクト、期限を変更します。開始日、親タスク、カスタムプロパティは「その他の操作」にあります。スキップされたタスクがあれば「この件だけを選択」で選び直して対応できます。",
          },
          ko: {
            title: "여러 태스크를 한 번에 편집하기",
            body: "목록에서 태스크를 여러 개 선택한 뒤 하단 바에서 라벨, 프로젝트, 마감일을 바꾸세요. 시작일, 상위 태스크, 사용자 지정 속성은 '더 보기'에 있습니다. 건너뛴 태스크가 있으면 '이 항목만 선택'으로 골라 따로 처리할 수 있습니다.",
          },
          fr: {
            title: "Modifiez plusieurs tâches à la fois",
            body: "Sélectionnez des tâches dans une liste, puis utilisez la barre du bas pour changer les étiquettes, le projet ou la date d'échéance ; Plus d'actions couvre la date de début, le parent et les propriétés personnalisées. Si certaines sont ignorées, cliquez sur Sélectionner seulement ces tâches pour les reprendre.",
          },
          es: {
            title: "Edita varias tareas a la vez",
            body: "Selecciona tareas en una lista y usa la barra inferior para cambiar etiquetas, proyecto o fecha límite; Más acciones incluye fecha de inicio, tarea padre y propiedades. Si alguna se omite, haz clic en Seleccionar solo estas.",
          },
          ru: {
            title: "Редактируйте сразу несколько задач",
            body: "Отметьте задачи в списке и измените метки, проект или срок на нижней панели; в меню «Ещё» доступны дата начала, родительская задача и свойства. Пропущенные задачи можно выделить одной кнопкой и повторить.",
          },
          "pt-BR": {
            title: "Edite várias tarefas de uma vez",
            body: "Selecione tarefas em uma lista e use a barra inferior para alterar etiquetas, projeto ou prazo; Mais ações inclui data de início, tarefa pai e propriedades personalizadas. Se alguma for ignorada, clique em Selecionar apenas estas para corrigir e tentar novamente.",
          },
          id: {
            title: "Edit banyak issue sekaligus",
            body: "Pilih issue di daftar, lalu gunakan bar di bagian bawah untuk mengubah label, project, atau tanggal jatuh tempo; More actions mencakup tanggal mulai, parent, dan custom property. Jika ada yang terlewat, klik Select only these untuk memperbaiki dan mencobanya lagi.",
          },
        },
      },
      {
        id: "agent-made-themes",
        icon: Sparkles,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=appearance` },
        copy: {
          en: {
            title: "Have an agent make your theme",
            body: "In a chat or an issue, ask any agent for a theme and describe the colors, background, or glass look you want. It builds and checks the theme and hands it to you; then switch to it in Settings → Appearance.",
          },
          "zh-Hans": {
            title: "让智能体帮你做主题",
            body: "在聊天或任务里请任意智能体做一个主题，说清想要的颜色、背景或玻璃效果。它会制作并检查好主题交给你，之后在「设置 → 外观」里切换即可。",
          },
          "zh-Hant": {
            title: "讓 AI 代理幫你做主題",
            body: "在聊天或任務裡請任一 AI 代理做一個主題，說清想要的顏色、背景或玻璃效果。它會製作並檢查好主題交給你，之後在「設定 → 外觀」裡切換即可。",
          },
          ja: {
            title: "エージェントにテーマを作ってもらう",
            body: "チャットやタスクで、好きなエージェントにテーマを頼み、色や背景、ガラス風の見た目など希望を伝えます。エージェントがテーマを作って確認し、渡してくれるので、「設定 → 外観」で切り替えます。",
          },
          ko: {
            title: "에이전트에게 테마 만들기 맡기기",
            body: "채팅이나 태스크에서 아무 에이전트에게 테마를 요청하고 원하는 색, 배경, 유리 효과를 설명하세요. 에이전트가 테마를 만들고 확인한 뒤 전달하면 '설정 → 모양'에서 바꿔 쓰면 됩니다.",
          },
          fr: {
            title: "Faites créer votre thème par un agent",
            body: "Dans une discussion ou une tâche, demandez un thème à n'importe quel agent en décrivant les couleurs, le fond ou l'effet verre souhaités. Il crée et vérifie le thème, puis vous le remet ; activez-le ensuite dans Paramètres → Apparence.",
          },
          es: {
            title: "Pide a un agente que cree tu tema",
            body: "En un chat o tarea, pide a cualquier agente un tema describiendo los colores, fondo o estilo que prefieras. El agente lo crea, lo valida y te lo entrega para activarlo en Ajustes → Apariencia.",
          },
          ru: {
            title: "Попросите агента создать тему оформления",
            body: "В чате или задаче опишите агенту нужные цвета, фон или стиль интерфейса. Он соберёт и проверит тему, после чего её можно включить в «Настройки → Внешний вид».",
          },
          "pt-BR": {
            title: "Peça a um agente para criar seu tema",
            body: "Em um chat ou tarefa, peça a qualquer agente um tema descrevendo cores, fundo ou efeito glass desejados. Ele gera, valida e entrega o tema para você; depois é só ativar em Configurações → Aparência.",
          },
          id: {
            title: "Minta agent membuat tema Anda",
            body: "Di chat atau issue, minta agent mana pun membuat tema dan jelaskan warna, latar belakang, atau tampilan glass yang Anda inginkan. Agent membuat dan memeriksa tema lalu menyerahkannya kepada Anda; setelah itu beralih ke tema tersebut di Settings → Appearance.",
          },
        },
      },
    ],
  },
  {
    version: "0.9.0",
    date: "2026-11-13",
    highlights: [
      {
        id: "community-themes",
        icon: Palette,
        hero: THEMES_HERO,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=appearance` },
        copy: {
          en: {
            title: "Install, import, or make a theme",
            body: "In Settings → Appearance, click Manage next to Theme to browse and install community themes, or use Import theme for a .zip or folder. Switch themes any time from Theme in the account menu.",
          },
          "zh-Hans": {
            title: "安装、导入或制作主题",
            body: "在「设置 → 外观」里点「主题」旁的「管理」，浏览并安装社区主题；也可以用「导入主题」导入 .zip 文件或文件夹。之后随时在账户菜单的「主题」里切换。",
          },
          "zh-Hant": {
            title: "安裝、匯入或製作主題",
            body: "在「設定 → 外觀」裡點「主題」旁的「管理」，瀏覽並安裝社群主題；也可以用「匯入主題」匯入 .zip 檔案或資料夾。之後隨時在帳戶選單的「主題」裡切換。",
          },
          ja: {
            title: "テーマをインストール、読み込み、作成",
            body: "「設定 → 外観」で「テーマ」の横の「管理」を押すと、コミュニティのテーマを探してインストールできます。.zip やフォルダーは「テーマを読み込む」から追加できます。切り替えはアカウントメニューの「テーマ」からいつでもできます。",
          },
          ko: {
            title: "테마 설치, 가져오기, 만들기",
            body: "'설정 → 모양'에서 '테마' 옆의 '관리'를 누르면 커뮤니티 테마를 둘러보고 설치할 수 있습니다. .zip 파일이나 폴더는 '테마 가져오기'로 추가하세요. 테마는 계정 메뉴의 '테마'에서 언제든 바꿀 수 있습니다.",
          },
          fr: {
            title: "Installez, importez ou créez un thème",
            body: "Dans Paramètres → Apparence, cliquez sur Gérer à côté de Thème pour parcourir et installer des thèmes de la communauté, ou utilisez Importer un thème pour un .zip ou un dossier. Changez de thème à tout moment depuis Thème dans le menu du compte.",
          },
          es: {
            title: "Instala, importa o crea un tema",
            body: "En Ajustes → Apariencia, haz clic en Gestionar junto a Tema para instalar temas de la comunidad, o usa Importar tema para un archivo .zip o carpeta. Cambia de tema en cualquier momento desde el menú de cuenta.",
          },
          ru: {
            title: "Устанавливайте и импортируйте темы",
            body: "В «Настройки → Внешний вид» нажмите «Управление» рядом с темой, чтобы установить темы сообщества или импортировать .zip / папку. Переключать темы можно в любой момент из меню аккаунта.",
          },
          "pt-BR": {
            title: "Instale, importe ou crie um tema",
            body: "Em Configurações → Aparência, clique em Gerenciar ao lado de Tema para explorar e instalar temas da comunidade, ou use Importar tema para um arquivo .zip ou pasta. Troque de tema a qualquer momento em Tema no menu da conta.",
          },
          id: {
            title: "Instal, impor, atau buat tema",
            body: "Di Settings → Appearance, klik Manage di samping Theme untuk menjelajahi dan menginstal tema komunitas, atau gunakan Import theme untuk file .zip atau folder. Ganti tema kapan saja dari Theme di menu akun.",
          },
        },
      },
      {
        id: "environment-controls",
        icon: Server,
        hero: ENVIRONMENTS_HERO,
        copy: {
          en: {
            title: "Run an issue's services from its sidebar",
            body: "Open an issue and use Start an environment under Environments in its sidebar. Each service's menu can view its logs, restart, or stop it, and desktop apps can be brought forward with Switch to window.",
          },
          "zh-Hans": {
            title: "在任务侧栏里管理服务",
            body: "打开一个任务，在侧栏「环境」里点「启动环境」。每个服务的菜单里可以查看日志、重启或停止；桌面应用可以用「切到窗口」切到前台。",
          },
          "zh-Hant": {
            title: "在任務側欄裡管理服務",
            body: "打開一個任務，在側欄「環境」裡點「啟動環境」。每個服務的選單裡可以查看日誌、重新啟動或停止；桌面應用程式可以用「切到視窗」切到前景。",
          },
          ja: {
            title: "タスクのサイドバーからサービスを操作",
            body: "タスクを開き、サイドバーの「環境」で「環境を起動」を選びます。各サービスのメニューからログの表示、再起動、停止ができ、デスクトップアプリは「ウィンドウに切り替え」で前面に出せます。",
          },
          ko: {
            title: "태스크 사이드바에서 서비스 관리",
            body: "태스크를 열고 사이드바의 '환경'에서 '환경 시작'을 누르세요. 서비스마다 메뉴에서 로그 보기, 재시작, 중지를 할 수 있고, 데스크톱 앱은 '창으로 전환'으로 앞으로 가져올 수 있습니다.",
          },
          fr: {
            title: "Pilotez les services d'une tâche depuis sa barre latérale",
            body: "Ouvrez une tâche et choisissez Démarrer un environnement sous Environnements dans sa barre latérale. Le menu de chaque service permet de voir les journaux, de le redémarrer ou de l'arrêter, et Afficher la fenêtre met une app de bureau au premier plan.",
          },
          es: {
            title: "Ejecuta los servicios de una tarea desde su barra lateral",
            body: "Abre una tarea y usa Iniciar un entorno en Entornos. El menú de cada servicio permite ver registros, reiniciar o detenerlo, y en escritorio puedes traer ventanas al frente con Cambiar a ventana.",
          },
          ru: {
            title: "Управляйте сервисами задачи с боковой панели",
            body: "Откройте задачу и запустите окружение в разделе «Окружения». Из меню каждого сервиса можно открыть логи, перезапустить или остановить его, а на десктопе — перейти прямо в окно приложения.",
          },
          "pt-BR": {
            title: "Gerencie serviços de uma tarefa pela barra lateral",
            body: "Abra uma tarefa e use Iniciar um ambiente em Ambientes na barra lateral. O menu de cada serviço permite ver logs, reiniciar ou parar, e apps desktop podem ser trazidos à frente com Alternar para janela.",
          },
          id: {
            title: "Jalankan service sebuah issue dari sidebar-nya",
            body: "Buka issue dan gunakan Start an environment di bawah Environments pada sidebar-nya. Menu tiap service dapat melihat log, me-restart, atau menghentikannya, dan aplikasi desktop dapat dibawa ke depan dengan Switch to window.",
          },
        },
      },
      {
        id: "chat-annotations",
        icon: Quote,
        hero: ANNOTATIONS_HERO,
        action: { kind: "route", to: (p) => p.chat() },
        copy: {
          en: {
            title: "Annotate an agent's chat reply",
            body: "In Chat, select text in an agent's reply and add a note. Saved notes wait in the message box and are sent with your next message, with or without more text.",
          },
          "zh-Hans": {
            title: "批注智能体的聊天回复",
            body: "在「聊天」里选中智能体回复中的文字并添加批注。保存的批注会留在输入框里，随下一条消息一起发送，也可以不另写文字直接发送。",
          },
          "zh-Hant": {
            title: "批註 AI 代理的聊天回覆",
            body: "在「聊天」裡選取 AI 代理回覆中的文字並新增批註。儲存的批註會留在輸入框裡，隨下一則訊息一起送出，也可以不另寫文字直接送出。",
          },
          ja: {
            title: "エージェントのチャット返信に注釈を付ける",
            body: "「チャット」でエージェントの返信のテキストを選び、注釈を追加します。保存した注釈は入力欄に残り、次のメッセージと一緒に送られます。注釈だけを送ることもできます。",
          },
          ko: {
            title: "에이전트 채팅 답변에 주석 달기",
            body: "'채팅'에서 에이전트 답변의 텍스트를 선택하고 주석을 추가하세요. 저장한 주석은 입력창에 남아 다음 메시지와 함께 보내지며, 주석만 보낼 수도 있습니다.",
          },
          fr: {
            title: "Annotez la réponse d'un agent dans une discussion",
            body: "Dans Discussion, sélectionnez du texte dans la réponse d'un agent et ajoutez une note. Les notes enregistrées restent dans la zone de saisie et partent avec votre prochain message, avec ou sans texte en plus.",
          },
          es: {
            title: "Anota la respuesta de un agente en el chat",
            body: "En el chat, selecciona texto de una respuesta del agente y añade una nota. Las notas guardadas esperan en el cuadro de texto y se envían con tu siguiente mensaje.",
          },
          ru: {
            title: "Оставляйте пометки к ответам агента",
            body: "В чате выделите фрагмент ответа агента и добавьте заметку. Сохранённые заметки ждут в поле ввода и отправляются вместе со следующим сообщением.",
          },
          "pt-BR": {
            title: "Anote trechos da resposta do agente no chat",
            body: "No Chat, selecione texto na resposta de um agente e adicione uma anotação. As anotações salvas ficam na caixa de mensagem e são enviadas com sua próxima mensagem, com ou sem texto adicional.",
          },
          id: {
            title: "Beri catatan pada balasan chat agent",
            body: "Di Chat, pilih teks pada balasan agent dan tambahkan catatan. Catatan yang tersimpan menunggu di kotak pesan dan dikirim bersama pesan Anda berikutnya, dengan atau tanpa teks tambahan.",
          },
        },
      },
    ],
  },
  {
    version: "0.8.2",
    date: "2026-11-10",
    highlights: [
      {
        id: "appearance-themes",
        icon: Palette,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=appearance` },
        copy: {
          en: {
            title: "Pick a theme and fonts in Appearance",
            body: "Go to Settings → Appearance to choose one of five built-in themes. You can also set fonts and sizes for the interface and for content, and adjust density and contrast. Your choices are saved on this device.",
          },
          "zh-Hans": {
            title: "在「外观」里选择主题和字体",
            body: "进入「设置 → 外观」，从 5 套内置主题中选一套。还可以分别设置界面文字和内容文字的字体与字号，并调整信息密度和对比度。这些选择保存在本设备上。",
          },
          "zh-Hant": {
            title: "在「外觀」裡選擇主題和字型",
            body: "進入「設定 → 外觀」，從 5 套內建主題中選一套。還可以分別設定介面文字和內容文字的字型與字級，並調整資訊密度和對比度。這些選擇儲存在本裝置上。",
          },
          ja: {
            title: "「外観」でテーマとフォントを選ぶ",
            body: "「設定 → 外観」で 5 つの組み込みテーマから選べます。インターフェースと本文のフォントや文字サイズ、表示密度やコントラストも調整できます。設定はこのデバイスに保存されます。",
          },
          ko: {
            title: "'모양'에서 테마와 글꼴 고르기",
            body: "'설정 → 모양'에서 기본 제공 테마 5가지 중 하나를 고르세요. 인터페이스와 본문의 글꼴과 글자 크기, 밀도와 대비도 조절할 수 있습니다. 설정은 이 기기에 저장됩니다.",
          },
          fr: {
            title: "Choisissez un thème et des polices dans Apparence",
            body: "Allez dans Paramètres → Apparence pour choisir l'un des cinq thèmes intégrés. Vous pouvez aussi régler les polices et tailles de l'interface et du contenu, ainsi que la densité et le contraste. Vos choix sont enregistrés sur cet appareil.",
          },
          es: {
            title: "Elige tema y tipografía en Apariencia",
            body: "Ve a Ajustes → Apariencia para elegir entre cinco temas integrados, configurar fuentes y tamaños de interfaz y contenido, y ajustar densidad y contraste en este dispositivo.",
          },
          ru: {
            title: "Выбирайте тему и шрифты во «Внешнем виде»",
            body: "Откройте «Настройки → Внешний вид», чтобы выбрать одну из пяти встроенных тем, настроить шрифты, размеры текста, плотность и контрастность для этого устройства.",
          },
          "pt-BR": {
            title: "Escolha tema e fontes em Aparência",
            body: "Acesse Configurações → Aparência para escolher um dos cinco temas integrados. Você também pode definir fontes e tamanhos para a interface e para o conteúdo, além de ajustar densidade e contraste. Suas escolhas ficam salvas neste dispositivo.",
          },
          id: {
            title: "Pilih tema dan font di Appearance",
            body: "Buka Settings → Appearance untuk memilih salah satu dari lima tema bawaan. Anda juga dapat mengatur font dan ukuran untuk antarmuka dan konten, serta menyesuaikan kerapatan dan kontras. Pilihan Anda disimpan di perangkat ini.",
          },
        },
      },
      {
        id: "private-projects",
        icon: Lock,
        action: { kind: "route", to: (p) => p.projects() },
        copy: {
          en: {
            title: "Keep a project to its members",
            body: "When you create a project, or later in its properties, set Access to Project members only and add the people who need it. Its issues, comments, and attachments are then visible only to them and to workspace owners and admins.",
          },
          "zh-Hans": {
            title: "让项目只对成员可见",
            body: "创建项目时，或之后在项目属性里，把「访问权限」设为「仅项目成员」，再添加需要的人。项目中的任务、评论和附件就只有他们以及工作区所有者和管理员能看到。",
          },
          "zh-Hant": {
            title: "讓專案只對成員可見",
            body: "建立專案時，或之後在專案屬性裡，把「存取權限」設為「僅專案成員」，再新增需要的人。專案中的任務、評論和附件就只有他們以及工作區所有者和管理員能看到。",
          },
          ja: {
            title: "プロジェクトをメンバーだけに公開",
            body: "プロジェクトを作るとき、またはあとからプロパティで「アクセス権」を「プロジェクトメンバーのみ」にし、必要な人を追加します。そのタスク、コメント、添付ファイルは、メンバーとワークスペースのオーナー・管理者だけが見られます。",
          },
          ko: {
            title: "프로젝트를 멤버에게만 공개",
            body: "프로젝트를 만들 때나 나중에 속성에서 '접근 권한'을 '프로젝트 멤버만'으로 정하고 필요한 사람을 추가하세요. 그 프로젝트의 태스크, 댓글, 첨부 파일은 멤버와 워크스페이스 소유자·관리자만 볼 수 있습니다.",
          },
          fr: {
            title: "Réservez un projet à ses membres",
            body: "À la création d'un projet, ou plus tard dans ses propriétés, réglez Accès sur Membres du projet uniquement et ajoutez les personnes concernées. Ses tâches, commentaires et pièces jointes ne sont alors visibles que par elles et par les propriétaires et admins de l'espace de travail.",
          },
          es: {
            title: "Limita un proyecto a sus miembros",
            body: "Al crear un proyecto o en sus propiedades, establece Acceso en Solo miembros del proyecto y añade a las personas necesarias. Sus tareas, comentarios y adjuntos solo serán visibles para ellos y los administradores.",
          },
          ru: {
            title: "Ограничьте доступ к проекту его участниками",
            body: "При создании проекта или в его свойствах выберите «Только участники проекта» и добавьте нужных людей. Задачи, комментарии и вложения увидят только они, а также владельцы и администраторы рабочего пространства.",
          },
          "pt-BR": {
            title: "Restrinja um projeto aos seus membros",
            body: "Ao criar um projeto, ou depois nas propriedades, defina Acesso como Apenas membros do projeto e adicione quem precisa. Suas tarefas, comentários e anexos ficam visíveis apenas para eles e para proprietários e administradores do espaço de trabalho.",
          },
          id: {
            title: "Batasi project hanya untuk anggotanya",
            body: "Saat membuat project, atau nanti di propertinya, atur Access ke Project members only dan tambahkan orang yang membutuhkannya. Issue, komentar, dan lampirannya kemudian hanya terlihat oleh mereka serta owner dan admin workspace.",
          },
        },
      },
      {
        id: "issue-environments",
        icon: Server,
        copy: {
          en: {
            title: "See the services an issue started",
            body: "Open an issue and check Environments in its sidebar for the services its agent runs started, with status, link, and time left. On macOS and Linux, agents can keep a service running with multica env start.",
          },
          "zh-Hans": {
            title: "查看任务启动的服务",
            body: "打开一个任务，在侧栏的「环境」里查看智能体运行时启动的服务，以及状态、链接和剩余时间。在 macOS 和 Linux 上，智能体可以用 multica env start 让服务持续运行。",
          },
          "zh-Hant": {
            title: "查看任務啟動的服務",
            body: "打開一個任務，在側欄的「環境」裡查看 AI 代理執行時啟動的服務，以及狀態、連結和剩餘時間。在 macOS 和 Linux 上，AI 代理可以用 multica env start 讓服務持續執行。",
          },
          ja: {
            title: "タスクが起動したサービスを確認",
            body: "タスクを開き、サイドバーの「環境」で、エージェントの実行が起動したサービスとその状態、リンク、残り時間を確認できます。macOS と Linux では、エージェントが multica env start でサービスを動かし続けられます。",
          },
          ko: {
            title: "태스크가 시작한 서비스 보기",
            body: "태스크를 열고 사이드바의 '환경'에서 에이전트 실행이 시작한 서비스와 상태, 링크, 남은 시간을 확인하세요. macOS와 Linux에서는 에이전트가 multica env start로 서비스를 계속 실행해 둘 수 있습니다.",
          },
          fr: {
            title: "Voyez les services lancés par une tâche",
            body: "Ouvrez une tâche et consultez Environnements dans sa barre latérale : services lancés par les exécutions de l'agent, avec leur état, leur lien et le temps restant. Sur macOS et Linux, les agents peuvent garder un service actif avec multica env start.",
          },
          es: {
            title: "Consulta los servicios iniciados por una tarea",
            body: "Abre una tarea y revisa Entornos en su barra lateral para ver los servicios que iniciaron sus agentes, con estado, enlace y tiempo restante. En macOS y Linux los agentes pueden mantener servicios con multica env start.",
          },
          ru: {
            title: "Отслеживайте сервисы, запущенные задачей",
            body: "Откройте задачу и проверьте раздел «Окружения» на боковой панели — там показаны сервисы, запущенные агентами, их статус, ссылка и оставшееся время работы.",
          },
          "pt-BR": {
            title: "Veja os serviços iniciados por uma tarefa",
            body: "Abra uma tarefa e confira Ambientes na barra lateral para ver os serviços iniciados pelas execuções dos agentes, com status, link e tempo restante. No macOS e no Linux, agentes mantêm serviços ativos com multica env start.",
          },
          id: {
            title: "Lihat service yang dimulai sebuah issue",
            body: "Buka issue dan periksa Environments di sidebar-nya untuk melihat service yang dijalankan agent-nya, lengkap dengan status, tautan, dan sisa waktu. Di macOS dan Linux, agent dapat menjaga service tetap berjalan dengan multica env start.",
          },
        },
      },
    ],
  },
  {
    version: "0.8.1",
    date: "2026-11-06",
    highlights: [
      {
        id: "skill-versions",
        icon: History,
        action: { kind: "route", to: (p) => p.skills() },
        copy: {
          en: {
            title: "Restore an earlier version of a skill",
            body: "Open a skill and go to History to see what each saved version contained. Restore one, and it becomes the newest version for your agents' next runs.",
          },
          "zh-Hans": {
            title: "把 skill 恢复到旧版本",
            body: "打开一个 skill，进入「历史」查看每个已保存版本的内容。恢复其中一个后，它会成为最新版本，智能体下次运行时使用。",
          },
          "zh-Hant": {
            title: "把 skill 還原到舊版本",
            body: "打開一個 skill，進入「歷史」查看每個已儲存版本的內容。還原其中一個後，它會成為最新版本，AI 代理下次執行時使用。",
          },
          ja: {
            title: "スキルを以前のバージョンに復元",
            body: "スキルを開いて「履歴」に進むと、保存した各バージョンの内容を確認できます。復元したバージョンが最新になり、エージェントは次回の実行から使います。",
          },
          ko: {
            title: "스킬을 이전 버전으로 복원",
            body: "스킬을 열고 '기록'으로 가면 저장된 버전마다 내용을 볼 수 있습니다. 하나를 복원하면 최신 버전이 되고, 에이전트는 다음 실행부터 사용합니다.",
          },
          fr: {
            title: "Restaurez une ancienne version d'un skill",
            body: "Ouvrez un skill et allez dans Historique pour voir le contenu de chaque version enregistrée. Restaurez-en une : elle devient la version la plus récente pour les prochaines exécutions de vos agents.",
          },
          es: {
            title: "Restaura una versión anterior de una habilidad",
            body: "Abre una habilidad y ve a Historial para inspeccionar cada versión guardada. Al restaurar una, pasa a ser la versión más reciente para las próximas ejecuciones.",
          },
          ru: {
            title: "Восстанавливайте прошлые версии навыков",
            body: "Откройте навык и перейдите в «Историю», чтобы посмотреть сохранённые версии. Восстановленная версия станет актуальной для следующих запусков агентов.",
          },
          "pt-BR": {
            title: "Restaure uma versão anterior de uma skill",
            body: "Abra uma skill e acesse Histórico para ver o conteúdo de cada versão salva. Restaure qualquer uma para torná-la a versão mais recente nas próximas execuções dos seus agentes.",
          },
          id: {
            title: "Pulihkan versi skill sebelumnya",
            body: "Buka skill dan masuk ke History untuk melihat isi tiap versi yang tersimpan. Pulihkan salah satunya, dan versi itu menjadi yang terbaru untuk run agent Anda berikutnya.",
          },
        },
      },
      {
        id: "unread-view",
        icon: CircleDot,
        action: { kind: "route", to: (p) => p.views() },
        copy: {
          en: {
            title: "See only unread issues",
            body: "In Views, star the built-in Unread view to add it to the sidebar. You can also filter any view by Read state → Unread.",
          },
          "zh-Hans": {
            title: "只看未读任务",
            body: "在「视图」里给内置的「未读」视图加星标，就能把它放进侧栏。也可以在任何视图里按「阅读状态 → 未读」筛选。",
          },
          "zh-Hant": {
            title: "只看未讀任務",
            body: "在「檢視」裡為內建的「未讀」檢視加上星號，就能把它放進側欄。也可以在任何檢視裡按「閱讀狀態 → 未讀」篩選。",
          },
          ja: {
            title: "未読のタスクだけを表示",
            body: "「ビュー」で組み込みの「未読」ビューにスターを付けると、サイドバーに追加されます。どのビューでも「既読状態 → 未読」で絞り込めます。",
          },
          ko: {
            title: "읽지 않은 태스크만 보기",
            body: "'뷰'에서 기본 제공 '읽지 않음' 뷰에 별표를 달면 사이드바에 추가됩니다. 어느 뷰에서든 '읽음 상태 → 읽지 않음'으로 필터링할 수도 있습니다.",
          },
          fr: {
            title: "N'affichez que les tâches non lues",
            body: "Dans Vues, ajoutez l'étoile à la vue intégrée Non lu pour l'afficher dans la barre latérale. Vous pouvez aussi filtrer n'importe quelle vue par État de lecture → Non lu.",
          },
          es: {
            title: "Muestra solo tareas sin leer",
            body: "En Vistas, marca con estrella la vista Sin leer para añadirla a la barra lateral. También puedes filtrar cualquier vista por Estado de lectura → Sin leer.",
          },
          ru: {
            title: "Показывайте только непрочитанные задачи",
            body: "В «Представлениях» добавьте встроенный вид «Непрочитанные» на боковую панель или отфильтруйте любой список по «Статус прочтения → Непрочитанные».",
          },
          "pt-BR": {
            title: "Veja apenas tarefas não lidas",
            body: "Em Visualizações, favorite a visualização integrada Não lidas para fixá-la na barra lateral. Você também pode filtrar qualquer visualização por Estado de leitura → Não lida.",
          },
          id: {
            title: "Lihat hanya issue yang belum dibaca",
            body: "Di Views, beri bintang pada tampilan bawaan Unread untuk menambahkannya ke sidebar. Anda juga dapat memfilter tampilan mana pun dengan Read state → Unread.",
          },
        },
      },
      {
        id: "pin-workspaces",
        icon: Pin,
        copy: {
          en: {
            title: "Pin your main workspaces",
            body: "Open the workspace switcher and click the pin next to a workspace to keep it at the top. Unread dots still show on pinned workspaces.",
          },
          "zh-Hans": {
            title: "置顶常用工作区",
            body: "打开工作区切换菜单，点工作区旁的图钉即可把它固定在顶部。置顶的工作区照样显示未读提示。",
          },
          "zh-Hant": {
            title: "置頂常用工作區",
            body: "打開工作區切換選單，點工作區旁的圖釘即可把它固定在頂部。置頂的工作區照樣顯示未讀提示。",
          },
          ja: {
            title: "よく使うワークスペースをピン留め",
            body: "ワークスペースの切り替えメニューを開き、ワークスペースの横にあるピンをクリックすると上部に固定されます。ピン留めしても未読の表示は残ります。",
          },
          ko: {
            title: "자주 쓰는 워크스페이스 고정",
            body: "워크스페이스 전환 메뉴를 열고 워크스페이스 옆의 핀을 누르면 맨 위에 고정됩니다. 고정한 워크스페이스에도 읽지 않음 표시는 그대로 나옵니다.",
          },
          fr: {
            title: "Épinglez vos espaces de travail principaux",
            body: "Ouvrez le sélecteur d'espaces de travail et cliquez sur l'épingle à côté d'un espace pour le garder en haut. Les indicateurs de non-lu restent visibles.",
          },
          es: {
            title: "Fija tus espacios de trabajo principales",
            body: "Abre el selector de espacios de trabajo y haz clic en el pin junto a un espacio para mantenerlo arriba. Los indicadores de no leídos siguen visibles.",
          },
          ru: {
            title: "Закрепляйте основные рабочие пространства",
            body: "Откройте переключатель рабочих пространств и нажмите значок булавки, чтобы держать нужные сверху. Индикаторы непрочитанных сохраняются.",
          },
          "pt-BR": {
            title: "Fixe seus principais espaços de trabalho",
            body: "Abra o seletor de espaços de trabalho e clique no alfinete ao lado de um espaço de trabalho para mantê-lo no topo. Os indicadores de não lidas continuam aparecendo nos fixados.",
          },
          id: {
            title: "Sematkan workspace utama Anda",
            body: "Buka workspace switcher dan klik pin di samping workspace untuk menjaganya tetap di atas. Titik belum dibaca tetap muncul pada workspace yang disematkan.",
          },
        },
      },
    ],
  },
  {
    version: "0.8.0",
    date: "2026-11-03",
    highlights: [
      {
        id: "workspace-layout",
        icon: PanelLeft,
        copy: {
          en: {
            title: "A new workspace layout",
            body: "The bar on the left switches between Work, Team, Chat, Inbox, and Auto. Collapse or resize the side panel next to it to make room.",
          },
          "zh-Hans": {
            title: "全新工作区布局",
            body: "左侧的导航栏在 工作、团队、聊天、收件箱 和 自动化 之间切换，旁边的侧边面板可以折叠，也可以拖动调整宽度。",
          },
          "zh-Hant": {
            title: "全新工作區佈局",
            body: "左側的導覽列在 工作、團隊、聊天、收件箱 和 自動化 之間切換，旁邊的側邊面板可以收合，也可以拖曳調整寬度。",
          },
          ja: {
            title: "新しいワークスペースレイアウト",
            body: "左のバーで 作業・チーム・チャット・受信箱・自動化 を切り替えられます。隣のサイドパネルは折りたたんだり、幅を変えたりできます。",
          },
          ko: {
            title: "새 워크스페이스 레이아웃",
            body: "왼쪽 바에서 작업, 팀, 채팅, 인박스, 자동화를 오갈 수 있습니다. 옆의 사이드 패널은 접거나 너비를 조절할 수 있습니다.",
          },
          fr: {
            title: "Une nouvelle mise en page",
            body: "La barre de gauche bascule entre Travail, Équipe, Chat, Boîte et Auto. Repliez ou redimensionnez le panneau latéral voisin pour gagner de la place.",
          },
          es: {
            title: "Nuevo diseño del espacio de trabajo",
            body: "La barra izquierda alterna entre Trabajo, Equipo, Chat, Bandeja de entrada y Autopilot. Contrae o redimensiona el panel lateral para ganar espacio.",
          },
          ru: {
            title: "Новый макет рабочего пространства",
            body: "Левая панель переключает разделы «Работа», «Команда», «Чат», «Входящие» и «Автопилот». Боковую панель рядом можно свернуть или изменить её ширину.",
          },
          "pt-BR": {
            title: "Novo layout do espaço de trabalho",
            body: "A barra à esquerda alterna entre Trabalho, Equipe, Chat, Caixa de entrada e Auto. Recolha ou redimensione o painel lateral ao lado para ganhar espaço.",
          },
          id: {
            title: "Tata letak workspace baru",
            body: "Bar di sebelah kiri berpindah antara Work, Team, Chat, Inbox, dan Auto. Ciutkan atau ubah ukuran panel samping di sebelahnya untuk memberi ruang.",
          },
        },
      },
      {
        id: "views",
        icon: Layers,
        action: { kind: "route", to: (p) => p.views() },
        copy: {
          en: {
            title: "Rebuilt views",
            body: "Save views as favorites, combine or exclude filters, and filter by agent status or “Me and my agents”.",
          },
          "zh-Hans": {
            title: "重做的视图",
            body: "可以收藏视图、组合或排除筛选条件，还能按智能体状态或“我和我的智能体”筛选。",
          },
          "zh-Hant": {
            title: "重做的檢視",
            body: "可以收藏檢視、組合或排除篩選條件，還能按 AI 代理狀態或「我和我的 AI 代理」篩選。",
          },
          ja: {
            title: "作り直したビュー",
            body: "ビューをお気に入りに保存し、フィルターを組み合わせたり除外したりできます。エージェントの状態や「自分と自分のエージェント」でも絞り込めます。",
          },
          ko: {
            title: "새로 만든 뷰",
            body: "뷰를 즐겨찾기에 저장하고, 필터를 조합하거나 제외할 수 있습니다. 에이전트 상태나 ‘나와 내 에이전트’로도 필터링할 수 있습니다.",
          },
          fr: {
            title: "Des vues repensées",
            body: "Ajoutez des vues en favori, combinez ou excluez des filtres, et filtrez par statut d'agent ou « Moi et mes agents ».",
          },
          es: {
            title: "Vistas renovadas",
            body: "Guarda vistas en favoritos, combina o excluye filtros y filtra por estado del agente o «Yo y mis agentes».",
          },
          ru: {
            title: "Обновлённые представления",
            body: "Добавляйте представления в избранное, комбинируйте или исключайте фильтры, а также фильтруйте по статусу агента или «Я и мои агенты».",
          },
          "pt-BR": {
            title: "Visualizações reconstruídas",
            body: "Salve visualizações como favoritas, combine ou exclua filtros e filtre por status do agente ou “Eu e meus agentes”.",
          },
          id: {
            title: "View yang dibangun ulang",
            body: "Simpan view sebagai favorit, gabungkan atau kecualikan filter, dan filter berdasarkan status agent atau “Me and my agents”.",
          },
        },
      },
      {
        id: "runtime-concurrency",
        icon: Gauge,
        action: { kind: "route", to: (p) => p.runtimes() },
        copy: {
          en: {
            title: "Limit concurrent runs per runtime",
            body: "Open a runtime and set how many runs it handles at once. Extra runs wait in the queue.",
          },
          "zh-Hans": {
            title: "限制运行时的并发数",
            body: "打开某个运行时，设置它同时处理多少个运行，超出的运行会排队等待。",
          },
          "zh-Hant": {
            title: "限制執行時的並行數",
            body: "打開某個執行時，設定它同時處理多少個執行，超出的執行會排隊等待。",
          },
          ja: {
            title: "ランタイムの同時実行数を制限",
            body: "ランタイムを開いて、同時に処理する実行の数を設定できます。上限を超えた実行はキューで待機します。",
          },
          ko: {
            title: "런타임별 동시 실행 제한",
            body: "런타임을 열어 한 번에 처리할 실행 수를 정할 수 있습니다. 한도를 넘는 실행은 대기열에서 기다립니다.",
          },
          fr: {
            title: "Limitez les exécutions simultanées par runtime",
            body: "Ouvrez un runtime et fixez combien d'exécutions il traite à la fois. Les suivantes attendent dans la file.",
          },
          es: {
            title: "Limita ejecuciones simultáneas por entorno de ejecución",
            body: "Abre un entorno de ejecución y define cuántas ejecuciones procesa a la vez. Las adicionales esperan en la cola.",
          },
          ru: {
            title: "Ограничивайте число одновременных запусков в среде выполнения",
            body: "Откройте среду выполнения и задайте лимит параллельных запусков. Остальные запуски будут ожидать в очереди.",
          },
          "pt-BR": {
            title: "Limite execuções simultâneas por runtime",
            body: "Abra um runtime e defina quantas execuções ele processa ao mesmo tempo. As execuções excedentes aguardam na fila.",
          },
          id: {
            title: "Batasi run bersamaan per runtime",
            body: "Buka runtime dan atur berapa banyak run yang ditangani sekaligus. Run tambahan menunggu di antrean.",
          },
        },
      },
    ],
  },
  {
    version: "0.7.2",
    date: "2026-10-30",
    highlights: [
      {
        id: "command-bar",
        icon: Command,
        action: { kind: "command-palette" },
        copy: {
          en: {
            title: "A new command bar",
            body: "Select a few issues and open the command bar to change them all at once. It also searches the workspace and turns a sentence into a new issue for an agent.",
          },
          "zh-Hans": {
            title: "全新命令栏",
            body: "选中几个任务后打开命令栏，就能一起修改。它还能搜索整个工作区，或把一句话变成交给智能体的新任务。",
          },
          "zh-Hant": {
            title: "全新命令列",
            body: "選取幾個任務後打開命令列，就能一起修改。它還能搜尋整個工作區，或把一句話變成交給 AI 代理的新任務。",
          },
          ja: {
            title: "新しいコマンドバー",
            body: "タスクをいくつか選んでコマンドバーを開くと、まとめて変更できます。ワークスペース全体の検索や、一文からエージェント向けの新しいタスクを作ることもできます。",
          },
          ko: {
            title: "새 명령 바",
            body: "태스크 몇 개를 선택하고 명령 바를 열면 한 번에 변경할 수 있습니다. 워크스페이스 전체를 검색하거나 한 문장으로 에이전트에게 맡길 새 태스크를 만들 수도 있습니다.",
          },
          fr: {
            title: "Une nouvelle barre de commandes",
            body: "Sélectionnez quelques tâches et ouvrez la barre de commandes pour les modifier en une fois. Elle cherche aussi dans tout l'espace de travail et transforme une phrase en nouvelle tâche pour un agent.",
          },
          es: {
            title: "Nueva barra de comandos",
            body: "Selecciona varias tareas y abre la barra de comandos para editarlas juntas. También busca en el espacio de trabajo y convierte una frase en una tarea para un agente.",
          },
          ru: {
            title: "Новая командная панель",
            body: "Выделите несколько задач и измените их разом через командную панель. Она также ищет по рабочему пространству и превращает фразу в новую задачу для агента.",
          },
          "pt-BR": {
            title: "Nova barra de comandos",
            body: "Selecione algumas tarefas e abra a barra de comandos para alterá-las em lote. Ela também pesquisa no espaço de trabalho e transforma uma frase em uma nova tarefa para um agente.",
          },
          id: {
            title: "Command bar baru",
            body: "Pilih beberapa issue lalu buka command bar untuk mengubah semuanya sekaligus. Command bar juga mencari di workspace dan mengubah sebuah kalimat menjadi issue baru untuk agent.",
          },
        },
      },
      {
        id: "property-options",
        icon: ListPlus,
        copy: {
          en: {
            title: "Up to 200 property options",
            body: "Single- and multi-select properties can hold up to 200 options, searchable by text or pinyin.",
          },
          "zh-Hans": {
            title: "属性选项增至 200 个",
            body: "单选和多选属性最多可设 200 个选项，支持按文字或拼音搜索。",
          },
          "zh-Hant": {
            title: "屬性選項增至 200 個",
            body: "單選和多選屬性最多可設 200 個選項，支援按文字或拼音搜尋。",
          },
          ja: {
            title: "プロパティの選択肢が 200 個まで",
            body: "単一選択・複数選択のプロパティに最大 200 個の選択肢を設定でき、文字やピンインで検索できます。",
          },
          ko: {
            title: "속성 옵션 최대 200개",
            body: "단일 선택과 다중 선택 속성에 옵션을 최대 200개까지 둘 수 있고, 텍스트나 병음으로 검색할 수 있습니다.",
          },
          fr: {
            title: "Jusqu'à 200 options par propriété",
            body: "Les propriétés à choix unique ou multiple acceptent jusqu'à 200 options, que l'on retrouve par texte ou en pinyin.",
          },
          es: {
            title: "Hasta 200 opciones por propiedad",
            body: "Las propiedades de selección única y múltiple admiten hasta 200 opciones con búsqueda por texto o pinyin.",
          },
          ru: {
            title: "До 200 вариантов в свойствах",
            body: "Свойства с одиночным и множественным выбором теперь поддерживают до 200 вариантов с поиском по тексту и пиньиню.",
          },
          "pt-BR": {
            title: "Até 200 opções em propriedades",
            body: "Propriedades de seleção única e múltipla suportam até 200 opções, pesquisáveis por texto ou pinyin.",
          },
          id: {
            title: "Hingga 200 opsi property",
            body: "Property single-select dan multi-select dapat menampung hingga 200 opsi, yang dapat dicari dengan teks atau pinyin.",
          },
        },
      },
    ],
  },
  {
    version: "0.7.1",
    date: "2026-10-27",
    highlights: [
      {
        id: "devin-cli",
        icon: Terminal,
        action: { kind: "route", to: (p) => p.runtimes() },
        copy: {
          en: {
            title: "Run tasks on Devin CLI",
            body: "Agents can run on your local Devin CLI, with session resume, project skills, and MCP.",
          },
          "zh-Hans": {
            title: "用本机的 Devin CLI 运行任务",
            body: "智能体可以在你本机的 Devin CLI 上运行，支持恢复会话、项目 skill 和 MCP。",
          },
          "zh-Hant": {
            title: "用本機的 Devin CLI 執行任務",
            body: "AI 代理可以在你本機的 Devin CLI 上執行，支援恢復工作階段、專案 skill 和 MCP。",
          },
          ja: {
            title: "Devin CLI でタスクを実行",
            body: "エージェントがローカルの Devin CLI で動くようになりました。セッションの再開、プロジェクトの skill、MCP に対応しています。",
          },
          ko: {
            title: "Devin CLI로 태스크 실행",
            body: "에이전트가 로컬 Devin CLI에서 실행됩니다. 세션 재개, 프로젝트 skill, MCP를 지원합니다.",
          },
          fr: {
            title: "Exécutez des tâches sur Devin CLI",
            body: "Les agents peuvent tourner sur votre Devin CLI local, avec reprise de session, skills de projet et MCP.",
          },
          es: {
            title: "Ejecuta tareas en Devin CLI",
            body: "Los agentes pueden ejecutarse en tu Devin CLI local con reanudación de sesión, habilidades del proyecto y MCP.",
          },
          ru: {
            title: "Запускайте задачи через Devin CLI",
            body: "Агенты могут работать через локальный Devin CLI с продолжением сессии, навыками проекта и MCP.",
          },
          "pt-BR": {
            title: "Execute tarefas no Devin CLI",
            body: "Agentes agora rodam no seu Devin CLI local, com retomada de sessão, skills de projeto e MCP.",
          },
          id: {
            title: "Jalankan task di Devin CLI",
            body: "Agent dapat berjalan di Devin CLI lokal Anda, dengan session resume, project skill, dan MCP.",
          },
        },
      },
      {
        id: "traditional-chinese",
        icon: Globe,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=preferences` },
        copy: {
          en: {
            title: "Multica in Traditional Chinese",
            body: "Switch the app language in Settings → Preferences.",
          },
          "zh-Hans": {
            title: "支持繁体中文",
            body: "在 设置 → 偏好设置 中切换界面语言。",
          },
          "zh-Hant": {
            title: "支援繁體中文",
            body: "在 設定 → 偏好設定 中切換介面語言。",
          },
          ja: {
            title: "繁体字中国語に対応",
            body: "設定 → 環境設定 で表示言語を切り替えられます。",
          },
          ko: {
            title: "번체 중국어 지원",
            body: "설정 → 환경설정에서 앱 언어를 바꿀 수 있습니다.",
          },
          fr: {
            title: "Multica en chinois traditionnel",
            body: "Changez la langue de l'application dans Paramètres → Préférences.",
          },
          es: {
            title: "Multica en chino tradicional",
            body: "Cambia el idioma de la aplicación en Ajustes → Preferencias.",
          },
          ru: {
            title: "Multica на традиционном китайском",
            body: "Переключить язык интерфейса можно в разделе «Настройки» → «Язык».",
          },
          "pt-BR": {
            title: "Multica em chinês tradicional",
            body: "Altere o idioma do aplicativo em Configurações → Preferências.",
          },
          id: {
            title: "Multica dalam Bahasa Mandarin Tradisional",
            body: "Ganti bahasa aplikasi di Settings → Preferences.",
          },
        },
      },
    ],
  },
  {
    version: "0.7.0",
    date: "2026-10-23",
    highlights: [
      {
        id: "workflows-for-everyone",
        icon: Workflow,
        action: { kind: "route", to: (p) => `${p.settings()}?tab=workflows` },
        copy: {
          en: {
            title: "Every member can create workflows",
            body: "Any member can create and duplicate workflows. Creators and admins can edit them and set up handoffs.",
          },
          "zh-Hans": {
            title: "所有成员都能创建工作流",
            body: "任何成员都可以创建和复制工作流，创建者和管理员可以编辑并设置交接。",
          },
          "zh-Hant": {
            title: "所有成員都能建立工作流",
            body: "任何成員都可以建立和複製工作流，建立者和管理員可以編輯並設定交接。",
          },
          ja: {
            title: "全メンバーがワークフローを作成可能に",
            body: "どのメンバーもワークフローを作成・複製できます。作成者と管理者は編集や引き継ぎの設定ができます。",
          },
          ko: {
            title: "모든 멤버가 워크플로 생성 가능",
            body: "모든 멤버가 워크플로를 만들고 복제할 수 있습니다. 생성자와 관리자는 편집하고 인계를 설정할 수 있습니다.",
          },
          fr: {
            title: "Tous les membres créent des workflows",
            body: "Chaque membre peut créer et dupliquer des workflows. Les créateurs et les admins peuvent les modifier et configurer les transferts.",
          },
          es: {
            title: "Cualquier miembro puede crear flujos de trabajo",
            body: "Todos los miembros pueden crear y duplicar flujos de trabajo. Los creadores y administradores pueden editarlos y configurar traspasos.",
          },
          ru: {
            title: "Рабочие процессы доступны каждому участнику",
            body: "Любой участник может создавать и дублировать рабочие процессы. Создатели и администраторы могут редактировать их и настраивать передачу задач.",
          },
          "pt-BR": {
            title: "Qualquer membro pode criar fluxos de trabalho",
            body: "Qualquer membro pode criar e duplicar fluxos de trabalho. Criadores e administradores podem editá-los e configurar repasses.",
          },
          id: {
            title: "Setiap anggota dapat membuat workflow",
            body: "Anggota mana pun dapat membuat dan menggandakan workflow. Pembuat dan admin dapat mengeditnya serta mengatur handoff.",
          },
        },
      },
      {
        id: "runtime-sharing",
        icon: Users,
        action: { kind: "route", to: (p) => p.runtimes() },
        copy: {
          en: {
            title: "Share a runtime with chosen members",
            body: "Pick exactly who can use a runtime, not just everyone or only you. Tightening access shows the affected agents first.",
          },
          "zh-Hans": {
            title: "把运行时共享给指定成员",
            body: "可以精确选择谁能使用某个运行时，而不只是所有人或仅自己。收紧权限前会先列出受影响的智能体。",
          },
          "zh-Hant": {
            title: "把執行時共享給指定成員",
            body: "可以精確選擇誰能使用某個執行時，而不只是所有人或僅自己。收緊權限前會先列出受影響的 AI 代理。",
          },
          ja: {
            title: "ランタイムを特定のメンバーと共有",
            body: "全員か自分だけかではなく、ランタイムを使える人を個別に選べます。権限を絞る前に影響を受けるエージェントが表示されます。",
          },
          ko: {
            title: "선택한 멤버와 런타임 공유",
            body: "모두 또는 나만이 아니라 런타임을 쓸 사람을 직접 고를 수 있습니다. 권한을 줄이기 전에 영향을 받는 에이전트를 먼저 보여 줍니다.",
          },
          fr: {
            title: "Partagez un runtime avec des membres choisis",
            body: "Choisissez précisément qui peut utiliser un runtime, pas seulement tout le monde ou vous seul. Restreindre l'accès affiche d'abord les agents concernés.",
          },
          es: {
            title: "Comparte un entorno de ejecución con miembros concretos",
            body: "Elige exactamente quién puede usar un entorno de ejecución, no solo todos o únicamente tú. Al restringir el acceso, primero verás los agentes afectados.",
          },
          ru: {
            title: "Делитесь средой выполнения с выбранными участниками",
            body: "Указывайте конкретных пользователей с доступом к среде выполнения, а не только «все» или «только я». При сужении доступа сначала показываются затронутые агенты.",
          },
          "pt-BR": {
            title: "Compartilhe um runtime com membros específicos",
            body: "Escolha exatamente quem pode usar um runtime, em vez de apenas todos ou somente você. Ao restringir o acesso, os agentes afetados são exibidos antes.",
          },
          id: {
            title: "Bagikan runtime ke anggota pilihan",
            body: "Pilih persis siapa yang dapat memakai runtime, bukan hanya semua orang atau hanya Anda. Saat akses diperketat, agent yang terdampak ditampilkan lebih dulu.",
          },
        },
      },
    ],
  },
];

export function highlightCopy(highlight: WhatsNewHighlight, language: string): HighlightCopy {
  return highlight.copy[language as SupportedLocale] ?? highlight.copy.en;
}
