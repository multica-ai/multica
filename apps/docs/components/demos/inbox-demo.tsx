"use client";

import { CLIP_MANIFEST } from "./clip-manifest";
import { EditorialClip, useDemoCopy } from "./demo-kit";

const copy = {
  ru: {
    title: "Разбор уведомлений во входящих раздела «Работа»",
    chapters: ["Открытие непрочитанного", "Архивирование на панели", "Вкладка архива"],
    caption: "Открытие уведомления переводит к комментарию с плавающей панелью над полем ввода; архивирование открывает следующий элемент без смены статуса задачи.",
  },
  en: {
    title: "Triage notifications in the Work panel Inbox",
    chapters: ["Open unread", "Triage from header", "Archived tab"],
    caption: "Opening a notification jumps to the comment with triage actions in the header and issue properties inline below the title; archiving advances to the next item without changing issue status.",
  },
  zh: {
    title: "在工作面板收件箱中高效处理通知",
    chapters: ["打开未读通知", "从页头处置并推进", "查看已归档标签"],
    caption: "点开通知直达对应评论，页头集中展示通知处置操作，任务属性内联在标题下方；归档（E）后自动推进到下一条，且不会修改任务状态。",
  },
  "zh-Hant": {
    title: "在工作面板收件箱中處理通知",
    chapters: ["開啟未讀通知", "從頁首處置並推進", "檢視已歸檔分頁"],
    caption: "點開通知直達評論，頁首集中顯示通知處置操作，任務屬性內嵌在標題下方；歸檔（E）後自動推進至下一條，且不會改變任務狀態。",
  },
  ja: {
    title: "ワークパネルのインボックスで通知を整理する",
    chapters: ["未読を開く", "ヘッダーから整理", "アーカイブ済み"],
    caption: "通知を開くと該当コメントへ移動し、ヘッダーに通知操作、タイトル下にタスク属性が並びます。アーカイブ（E）でステータスを変えずに次へ進みます。",
  },
  ko: {
    title: "작업 패널 인박스에서 알림 정리하기",
    chapters: ["읽지 않은 알림 열기", "헤더에서 처리", "보관됨 탭"],
    caption: "알림을 열면 해당 댓글로 이동하며 헤더에 알림 작업이, 제목 아래에 태스크 속성이 표시됩니다. 보관(E)하면 태스크 상태를 바꾸지 않고 다음 알림으로 이동합니다.",
  },
  fr: {
    title: "Trier les notifications dans la boîte de réception",
    chapters: ["Ouvrir non lu", "Traiter depuis l'en-tête", "Onglet Archivées"],
    caption: "Les actions de tri se trouvent dans l'en-tête et les propriétés de la tâche sous le titre ; archiver passe à la notification suivante sans modifier le statut de la tâche.",
  },
  "pt-BR": {
    title: "Organizar notificações na Caixa de entrada do painel de trabalho",
    chapters: ["Abrir não lida", "Organizar pelo cabeçalho", "Aba Arquivadas"],
    caption: "Abrir uma notificação leva direto ao comentário com as ações de triagem no cabeçalho e as propriedades da tarefa logo abaixo do título; arquivar avança para o próximo item sem alterar o status da tarefa.",
  },
};

export function InboxDemo() {
  const t = useDemoCopy(copy);
  const meta = CLIP_MANIFEST.inbox ?? { duration: 6.0, chapters: [] };
  const chapters = t.chapters.map((label, i) => ({
    label,
    at: meta.chapters[i]?.at ?? (i * meta.duration) / t.chapters.length,
  }));
  return <EditorialClip slug="inbox" title={t.title} chapters={chapters} duration={meta.duration} caption={t.caption} />;
}
