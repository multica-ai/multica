import { OFFICIAL_DOCS_URL } from "@multica/core/config";
import {
  docsLocalePrefix,
  isTraditionalChinese,
} from "../../common/docs-locale";

export function daemonRuntimesDocsHref(
  language?: string,
  docsBaseUrl: string = OFFICIAL_DOCS_URL,
): string {
  return `${docsBaseUrl}${docsLocalePrefix(language)}/daemon-runtimes`;
}

export function customRuntimeDocsHref(
  language?: string,
  docsBaseUrl: string = OFFICIAL_DOCS_URL,
): string {
  const base = daemonRuntimesDocsHref(language, docsBaseUrl);
  if (isTraditionalChinese(language)) {
    return `${base}#${encodeURIComponent("自定義執行時配置")}`;
  }
  if (language?.startsWith("zh")) {
    return `${base}#${encodeURIComponent("自定义运行时配置")}`;
  }
  if (language?.startsWith("ja")) {
    return `${base}#${encodeURIComponent("カスタムランタイムプロファイル")}`;
  }
  if (language?.startsWith("ko")) {
    return `${base}#${encodeURIComponent("사용자-지정-런타임-프로필")}`;
  }
  if (language?.startsWith("fr")) {
    return `${base}#${encodeURIComponent("profils-de-runtime-personnalisés")}`;
  }
  return `${base}#custom-runtime-profiles`;
}
