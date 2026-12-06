import type { SupportedLocale } from "@multica/core/i18n";
export { docsHrefForLocale } from "@/lib/docs-href";
import { getRequestLocale } from "@/lib/request-locale";

export const getUseCaseLocale = getRequestLocale;

type UseCaseText = {
  indexTitle: string;
  indexSubtitle: string;
  indexMetadataTitle: string;
  indexMetadataDescription: string;
  cardReadMore: string;
  tableOfContents: string;
};

export const useCaseText: Record<SupportedLocale, UseCaseText> = {
  en: {
    indexTitle: "Use cases",
    indexSubtitle:
      "See how teams organize people and agents together with Multica.",
    indexMetadataTitle: "Use cases",
    indexMetadataDescription:
      "See how teams put people and agents to work together with Multica.",
    cardReadMore: "Read →",
    tableOfContents: "On this page",
  },
  "zh-Hans": {
    indexTitle: "案例",
    indexSubtitle: "看看团队怎么用 Multica 把人和 agent 一起组织起来。",
    indexMetadataTitle: "案例",
    indexMetadataDescription:
      "看看团队怎么用 Multica 把人和 agent 一起组织起来。",
    cardReadMore: "阅读 →",
    tableOfContents: "目录",
  },
  "zh-Hant": {
    indexTitle: "案例",
    indexSubtitle: "看看團隊怎麼用 Multica 把人和 agent 一起組織起來。",
    indexMetadataTitle: "案例",
    indexMetadataDescription:
      "看看團隊怎麼用 Multica 把人和 agent 一起組織起來。",
    cardReadMore: "閱讀 →",
    tableOfContents: "目錄",
  },
  ko: {
    indexTitle: "사용 사례",
    indexSubtitle:
      "팀이 Multica로 사람과 에이전트를 함께 구성하는 방법을 확인해 보세요.",
    indexMetadataTitle: "사용 사례",
    indexMetadataDescription:
      "팀이 Multica로 사람과 에이전트를 함께 일하게 만드는 방법을 확인해 보세요.",
    cardReadMore: "읽기 →",
    tableOfContents: "이 페이지에서",
  },
  ja: {
    indexTitle: "ユースケース",
    indexSubtitle:
      "チームが Multica で人とエージェントをどう組み合わせて動かしているかをご覧ください。",
    indexMetadataTitle: "ユースケース",
    indexMetadataDescription:
      "チームが Multica で人とエージェントを一緒に働かせる方法をご覧ください。",
    cardReadMore: "続きを読む →",
    tableOfContents: "このページの内容",
  },
  es: {
    indexTitle: "Casos de uso",
    indexSubtitle:
      "Descubre cómo los equipos organizan a personas y agentes con Multica.",
    indexMetadataTitle: "Casos de uso",
    indexMetadataDescription:
      "Descubre cómo los equipos hacen trabajar juntas a personas y agentes con Multica.",
    cardReadMore: "Leer →",
    tableOfContents: "En esta página",
  },
  fr: {
    indexTitle: "Cas d'usage",
    indexSubtitle:
      "Découvrez comment les équipes organisent humains et agents ensemble avec Multica.",
    indexMetadataTitle: "Cas d'usage",
    indexMetadataDescription:
      "Découvrez comment les équipes font travailler humains et agents ensemble avec Multica.",
    cardReadMore: "Lire →",
    tableOfContents: "Sur cette page",
  },
  ru: {
    indexTitle: "Сценарии использования",
    indexSubtitle:
      "Посмотрите, как команды объединяют людей и агентов в Multica.",
    indexMetadataTitle: "Сценарии использования",
    indexMetadataDescription:
      "Посмотрите, как команды заставляют людей и агентов работать вместе в Multica.",
    cardReadMore: "Читать →",
    tableOfContents: "На этой странице",
  },
  "pt-BR": {
    indexTitle: "Casos de uso",
    indexSubtitle:
      "Veja como equipes organizam pessoas e agentes juntos no Multica.",
    indexMetadataTitle: "Casos de uso",
    indexMetadataDescription:
      "Veja como equipes colocam pessoas e agentes para trabalhar juntos no Multica.",
    cardReadMore: "Ler →",
    tableOfContents: "Nesta página",
  },
  id: {
    indexTitle: "Studi kasus",
    indexSubtitle:
      "Lihat bagaimana tim mengatur kolaborasi manusia dan agent dengan Multica.",
    indexMetadataTitle: "Studi kasus",
    indexMetadataDescription:
      "Lihat bagaimana tim membuat manusia dan agent bekerja sama dengan Multica.",
    cardReadMore: "Baca →",
    tableOfContents: "Di halaman ini",
  },
};
