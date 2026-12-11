"use client";

import { CLIP_MANIFEST } from "./clip-manifest";
import { EditorialClip, useDemoCopy } from "./demo-kit";

const copy = {
  en: {
    title: "Triage notifications in the Work panel Inbox",
    chapters: ["Open unread", "Archive from the action bar", "Archived tab"],
    caption: "Opening a notification jumps to the comment, with its action bar below the issue's scrollable content; archiving advances to the next item without changing issue status.",
  },
  zh: {
    title: "在工作面板收件箱中高效处理通知",
    chapters: ["打开未读通知", "从操作栏归档并推进", "查看已归档标签"],
    caption: "点开通知直达对应评论，任务滚动区域下方显示通知操作栏；归档（E）后自动推进到下一条，且不会修改任务状态。",
  },
  "zh-Hant": {
    title: "在工作面板收件箱中處理通知",
    chapters: ["開啟未讀通知", "從操作欄歸檔並推進", "檢視已歸檔分頁"],
    caption: "點開通知直達評論，任務捲動區域下方顯示通知操作欄；歸檔（E）後自動推進至下一條，且不會改變任務狀態。",
  },
  ja: {
    title: "ワークパネルのインボックスで通知を整理する",
    chapters: ["未読を開く", "アクションバーでアーカイブ", "アーカイブ済み"],
    caption: "通知を開くとタスクのスクロール領域の下にアクションバーが表示され、アーカイブ（E）で次へ進みます。タスクのステータスは変わりません。",
  },
  ko: {
    title: "작업 패널 인박스에서 알림 정리하기",
    chapters: ["읽지 않은 알림 열기", "작업 표시줄에서 보관", "보관됨 탭"],
    caption: "알림을 열면 태스크의 스크롤 영역 아래에 작업 표시줄이 표시되며, 보관(E)하면 태스크 상태를 바꾸지 않고 다음 알림으로 이동합니다.",
  },
  fr: {
    title: "Trier les notifications dans la boîte de réception",
    chapters: ["Ouvrir non lu", "Archiver depuis la barre d'actions", "Onglet Archivées"],
    caption: "La barre d'actions se trouve sous le contenu défilant de la tâche ; archiver passe à la notification suivante sans modifier le statut de la tâche.",
  },
  "pt-BR": {
    title: "Organizar notificações na Caixa de entrada do painel de trabalho",
    chapters: ["Abrir não lida", "Arquivar na barra de ações", "Aba Arquivadas"],
    caption: "Abrir uma notificação leva direto ao comentário, com a barra de ações abaixo do conteúdo rolável da tarefa; arquivar avança para o próximo item sem alterar o status da tarefa.",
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
