"use client";

import { CLIP_MANIFEST } from "./clip-manifest";
import { EditorialClip, useDemoCopy } from "./demo-kit";

const copy = {
  ru: {
    title: "Создание задачи с агентом (C)",
    chapters: ["Нажатие C", "Описание цели", "Создание и запуск"],
    caption: "Нажмите C в любом месте рабочего пространства, опишите цель обычным языком, и Multica подготовит и запустит задачу.",
  },
  en: {
    title: "Create an issue (C)",
    chapters: ["Press C", "Assign & describe", "Create & start"],
    caption: "Press C from anywhere in the workspace, pick a member, agent, or squad, and describe the goal — leave the title blank to auto-generate one.",
  },
  zh: {
    title: "按 C 快速创建任务",
    chapters: ["按 C 打开弹窗", "指派并描述目标", "创建并启动"],
    caption: "在工作区任意位置按 C 呼出统一新建任务窗，选好成员、智能体或小队并直接描述目标，标题留空即可自动总结。",
  },
  "zh-Hant": {
    title: "按 C 快速建立任務",
    chapters: ["按 C 開啟視窗", "指派並描述目標", "建立並啟動"],
    caption: "在工作區任一位置按 C 呼出統一建立任務視窗，選好成員、AI 代理或小隊並直接描述目標，標題留空即可自動總結。",
  },
  ja: {
    title: "タスクをすばやく作成 (C)",
    chapters: ["C キーで開く", "担当を選んで入力", "作成して開始"],
    caption: "ワークスペースのどこからでも C で統一作成ダイアログを開き、メンバー・エージェント・スクワッドを選んで説明を書くだけで起票できます。",
  },
  ko: {
    title: "태스크 빠르게 만들기 (C)",
    chapters: ["C 키로 열기", "담당자 지정 및 설명 입력", "생성 및 시작"],
    caption: "어디서나 C 키로 통합 생성 창을 열고 멤버·에이전트·스쿼드를 지정해 설명을 적으면 제목이 자동으로 채워집니다.",
  },
  fr: {
    title: "Créer une tâche (C)",
    chapters: ["Appuyer sur C", "Assigner et décrire", "Créer et démarrer"],
    caption: "Appuyez sur C n'importe où dans l'espace, choisissez un membre, un agent ou un squad et décrivez le besoin — laissez le titre vide pour le générer automatiquement.",
  },
  "pt-BR": {
    title: "Criar uma tarefa (C)",
    chapters: ["Pressionar C", "Atribuir e descrever", "Criar e iniciar"],
    caption: "Pressione C de qualquer lugar no espaço de trabalho, escolha um membro, agente ou squad e descreva o objetivo — deixe o título em branco para gerá-lo automaticamente.",
  },
};

export function IssueDraftDemo() {
  const t = useDemoCopy(copy);
  const meta = CLIP_MANIFEST["issue-draft"] ?? { duration: 5.5, chapters: [] };
  const chapters = t.chapters.map((label, i) => ({
    label,
    at: meta.chapters[i]?.at ?? (i * meta.duration) / t.chapters.length,
  }));
  return <EditorialClip slug="issue-draft" title={t.title} chapters={chapters} duration={meta.duration} caption={t.caption} />;
}
