"use client";

import { CLIP_MANIFEST } from "./clip-manifest";
import { EditorialClip, useDemoCopy } from "./demo-kit";

const copy = {
  ru: {
    title: "Задачи и контекст внутри проекта",
    chapters: ["Обзор проекта", "Задачи", "Общие ресурсы"],
    caption: "Проект отслеживает прогресс задач и передаёт своё описание, репозитории и рабочий процесс каждому запуску внутри него.",
  },
  en: {
    title: "Give a Lead Agent a goal inside a project",
    chapters: ["Confirm the plan", "Issues, shared", "Overview, shared"],
    caption: "You talk to your Lead Agent in private on the left. The issues it creates and the project's Overview, on the right, are shared with the team.",
  },
  zh: {
    title: "在项目里把目标交给 Lead Agent",
    chapters: ["确认方案", "共享的任务", "共享的概览"],
    caption: "左侧是你和 Lead Agent 的私密对话；右侧由它创建的任务和项目概览，团队都能看到。",
  },
  "zh-Hant": {
    title: "在專案裡把目標交給 Lead Agent",
    chapters: ["確認方案", "共享的任務", "共享的概覽"],
    caption: "左側是你和 Lead Agent 的私密對話；右側由它建立的任務和專案概覽，團隊都能看到。",
  },
  ja: {
    title: "プロジェクトで Lead Agent に目標を渡す",
    chapters: ["計画を確認", "共有されるタスク", "共有される概要"],
    caption: "左は Lead Agent との非公開の会話です。右側の、Lead Agent が作成したタスクとプロジェクトの概要はチームで共有されます。",
  },
  ko: {
    title: "프로젝트에서 Lead Agent에게 목표 맡기기",
    chapters: ["계획 확인", "공유되는 태스크", "공유되는 개요"],
    caption: "왼쪽은 Lead Agent와 나누는 비공개 대화입니다. 오른쪽에 Lead Agent가 만든 태스크와 프로젝트 개요는 팀과 공유됩니다.",
  },
  fr: {
    title: "Donner un objectif à un Lead Agent dans un projet",
    chapters: ["Valider le plan", "Tâches partagées", "Aperçu partagé"],
    caption: "À gauche, vous échangez en privé avec votre Lead Agent. À droite, les tâches qu'il crée et l'aperçu du projet sont partagés avec l'équipe.",
  },
  "pt-BR": {
    title: "Dê um objetivo a um Lead Agent em um projeto",
    chapters: ["Confirme o plano", "Tarefas compartilhadas", "Visão geral compartilhada"],
    caption: "À esquerda, você conversa em particular com seu Lead Agent. À direita, as tarefas que ele cria e a visão geral do projeto são compartilhadas com a equipe.",
  },
};

export function ProjectDemo() {
  const t = useDemoCopy(copy);
  const meta = CLIP_MANIFEST.project ?? { duration: 8.5, chapters: [] };
  const chapters = t.chapters.map((label, i) => ({
    label,
    at: meta.chapters[i]?.at ?? (i * meta.duration) / t.chapters.length,
  }));
  return <EditorialClip slug="project" title={t.title} chapters={chapters} duration={meta.duration} caption={t.caption} />;
}
