import type { Translations } from "fumadocs-ui/i18n";
import type { Lang } from "./i18n";

// Fumadocs built-in UI strings (search, TOC, last-updated, etc.) per locale.
// English uses Fumadocs defaults, so only the translated locales override them.
export const uiTranslations: Partial<Record<Lang, Partial<Translations>>> = {
  zh: {
    "Search(search trigger)": "搜索",
    "Search(search dialog)": "搜索",
    "No results found(search dialog)": "没有找到结果",
    "On this page(table of contents)": "本页目录",
    "No Headings(table of contents)": "无章节",
    "Last updated on(page footer)": "最后更新于",
    "Choose a language(language switcher)": "选择语言",
    "Choose a language(language switcher)(aria-label)": "选择语言",
    "Next Page(pagination)": "下一页",
    "Previous Page(pagination)": "上一页",
    "Toggle Theme(theme switcher)(aria-label)": "切换主题",
    "Edit on GitHub(edit page)": "在 GitHub 上编辑",
  },
  "zh-Hant": {
    "Search(search trigger)": "搜尋",
    "Search(search dialog)": "搜尋",
    "No results found(search dialog)": "找不到結果",
    "On this page(table of contents)": "本頁目錄",
    "No Headings(table of contents)": "沒有章節",
    "Last updated on(page footer)": "最後更新於",
    "Choose a language(language switcher)": "選擇語言",
    "Choose a language(language switcher)(aria-label)": "選擇語言",
    "Next Page(pagination)": "下一頁",
    "Previous Page(pagination)": "上一頁",
    "Toggle Theme(theme switcher)(aria-label)": "切換主題",
    "Edit on GitHub(edit page)": "在 GitHub 上編輯",
  },
  ko: {
    "Search(search trigger)": "검색",
    "Search(search dialog)": "검색",
    "No results found(search dialog)": "결과가 없습니다",
    "On this page(table of contents)": "이 페이지에서",
    "No Headings(table of contents)": "제목 없음",
    "Last updated on(page footer)": "마지막 업데이트",
    "Choose a language(language switcher)": "언어 선택",
    "Choose a language(language switcher)(aria-label)": "언어 선택",
    "Next Page(pagination)": "다음 페이지",
    "Previous Page(pagination)": "이전 페이지",
    "Toggle Theme(theme switcher)(aria-label)": "테마 변경",
    "Edit on GitHub(edit page)": "GitHub에서 편집",
  },
  ja: {
    "Search(search trigger)": "検索",
    "Search(search dialog)": "検索",
    "No results found(search dialog)": "結果が見つかりません",
    "On this page(table of contents)": "このページの内容",
    "No Headings(table of contents)": "見出しなし",
    "Last updated on(page footer)": "最終更新",
    "Choose a language(language switcher)": "言語を選択",
    "Choose a language(language switcher)(aria-label)": "言語を選択",
    "Next Page(pagination)": "次のページ",
    "Previous Page(pagination)": "前のページ",
    "Toggle Theme(theme switcher)(aria-label)": "テーマを変更",
    "Edit on GitHub(edit page)": "GitHub で編集",
  },
  fr: {
    "Search(search trigger)": "Rechercher",
    "Search(search dialog)": "Rechercher",
    "No results found(search dialog)": "Aucun résultat",
    "On this page(table of contents)": "Sur cette page",
    "No Headings(table of contents)": "Aucun titre",
    "Last updated on(page footer)": "Dernière mise à jour",
    "Choose a language(language switcher)": "Choisir la langue",
    "Choose a language(language switcher)(aria-label)": "Choisir la langue",
    "Next Page(pagination)": "Page suivante",
    "Previous Page(pagination)": "Page précédente",
    "Toggle Theme(theme switcher)(aria-label)": "Changer de thème",
    "Edit on GitHub(edit page)": "Modifier sur GitHub",
  },
  "pt-BR": {
    "Search(search trigger)": "Buscar",
    "Search(search dialog)": "Buscar",
    "No results found(search dialog)": "Nenhum resultado encontrado",
    "On this page(table of contents)": "Nesta página",
    "No Headings(table of contents)": "Sem títulos",
    "Last updated on(page footer)": "Última atualização em",
    "Choose a language(language switcher)": "Escolher idioma",
    "Choose a language(language switcher)(aria-label)": "Escolher idioma",
    "Next Page(pagination)": "Próxima página",
    "Previous Page(pagination)": "Página anterior",
    "Toggle Theme(theme switcher)(aria-label)": "Alternar tema",
    "Edit on GitHub(edit page)": "Editar no GitHub",
  },
  id: {
    "Search(search trigger)": "Cari",
    "Search(search dialog)": "Cari",
    "No results found(search dialog)": "Tidak ada hasil",
    "On this page(table of contents)": "Di halaman ini",
    "No Headings(table of contents)": "Tidak ada judul",
    "Last updated on(page footer)": "Terakhir diperbarui",
    "Choose a language(language switcher)": "Pilih bahasa",
    "Choose a language(language switcher)(aria-label)": "Pilih bahasa",
    "Next Page(pagination)": "Halaman berikutnya",
    "Previous Page(pagination)": "Halaman sebelumnya",
    "Toggle Theme(theme switcher)(aria-label)": "Ganti tema",
    "Edit on GitHub(edit page)": "Edit di GitHub",
  },
};

// Display name shown in the LanguageToggle dropdown.
export const localeLabels: Record<Lang, string> = {
  en: "English",
  zh: "简体中文",
  "zh-Hant": "繁體中文",
  ko: "한국어",
  ja: "日本語",
  fr: "Français",
  "pt-BR": "Português (Brasil)",
  id: "Bahasa Indonesia",
};

// Copy for the welcome page (Hero + Byline). Pages are translated as MDX;
// this dict only carries TSX-rendered chrome above the MDX body.
export const homeCopy = {
  en: {
    eyebrow: "Multica Docs",
    titleLead: "Humans and agents,",
    titleAccent: "in one place.",
    byline: ["Getting started", "Updated July 2026", "2 min read"],
  },
  zh: {
    eyebrow: "Multica 文档",
    titleLead: "Multica 是人类与 AI 智能体",
    titleAccent: "共同工作的地方。",
    byline: ["开始使用", "2026 年 7 月更新", "阅读约 2 分钟"],
  },
  "zh-Hant": {
    eyebrow: "Multica 文件",
    titleLead: "Multica 是人類與 AI 代理",
    titleAccent: "共同工作的地方。",
    byline: ["開始使用", "2026 年 7 月更新", "閱讀約 2 分鐘"],
  },
  ko: {
    eyebrow: "Multica 문서",
    titleLead: "사람과 에이전트,",
    titleAccent: "한곳에서.",
    byline: ["시작하기", "2026년 7월 업데이트", "약 2분 분량"],
  },
  ja: {
    eyebrow: "Multica ドキュメント",
    titleLead: "人とエージェントが、",
    titleAccent: "一つの場所に。",
    byline: ["はじめに", "2026年7月更新", "約2分で読めます"],
  },
  fr: {
    eyebrow: "Documentation Multica",
    titleLead: "Humains et agents,",
    titleAccent: "au même endroit.",
    byline: ["Premiers pas", "Mis à jour en juillet 2026", "2 min de lecture"],
  },
  "pt-BR": {
    eyebrow: "Documentação do Multica",
    titleLead: "Humanos e agentes, ",
    titleAccent: "no mesmo lugar.",
    byline: ["Primeiros passos", "Atualizado em julho de 2026", "2 min de leitura"],
  },
  id: {
    eyebrow: "Dokumentasi Multica",
    titleLead: "Manusia dan agent,",
    titleAccent: "dalam satu tempat.",
    byline: ["Memulai", "Diperbarui Juli 2026", "2 menit membaca"],
  },
} as const satisfies Record<Lang, unknown>;

// Chrome around the editorial demos embedded in docs pages. Each demo keeps
// its own scenario copy next to its component.
export const demoChromeCopy = {
  en: { play: "Play", pause: "Pause", replay: "Replay", reset: "Reset" },
  zh: { play: "播放", pause: "暂停", replay: "重播", reset: "重置" },
  "zh-Hant": { play: "播放", pause: "暫停", replay: "重播", reset: "重設" },
  ko: { play: "재생", pause: "일시정지", replay: "다시 보기", reset: "초기화" },
  ja: { play: "再生", pause: "一時停止", replay: "もう一度", reset: "リセット" },
  fr: { play: "Lire", pause: "Pause", replay: "Rejouer", reset: "Réinitialiser" },
  "pt-BR": { play: "Reproduzir", pause: "Pausar", replay: "Repetir", reset: "Redefinir" },
  id: { play: "Putar", pause: "Jeda", replay: "Ulangi", reset: "Atur ulang" },
} as const satisfies Record<Lang, unknown>;
