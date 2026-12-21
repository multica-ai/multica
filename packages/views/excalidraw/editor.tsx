"use client";

import { Excalidraw } from "@excalidraw/excalidraw";
import "@excalidraw/excalidraw/index.css";
import { useLocale } from "../i18n";
import type { ExcalidrawProps } from "@excalidraw/excalidraw/types";
import { useTheme } from "@multica/ui/components/common/theme-provider";

const drawingLanguages: Record<string, string> = {
  en: "en",
  es: "es-ES",
  fr: "fr-FR",
  ja: "ja-JP",
  ko: "ko-KR",
  "pt-BR": "pt-BR",
  ru: "ru-RU",
  "zh-Hans": "zh-CN",
  "zh-Hant": "zh-TW",
};

// Adapted from the CAR-712 embedded editor. The host owns persistence and
// navigation; the editor stays inside its host's client-only lazy boundary.
export function ExcalidrawEditor(props: ExcalidrawProps) {
  const { resolvedTheme } = useTheme();
  const locale = useLocale();
  return (
    <div data-slot="excalidraw-editor" className="h-full w-full">
      <Excalidraw theme={resolvedTheme === "dark" ? "dark" : "light"} langCode={drawingLanguages[locale] ?? "en"} {...props} />
    </div>
  );
}
