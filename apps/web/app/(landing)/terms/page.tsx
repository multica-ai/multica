import type { Metadata } from "next";
import { pageMetadata } from "@/features/landing/utils/page-metadata";
import { DocumentPage, DocumentSections } from "@/features/landing/components/document-page";
import { TERMS } from "@/features/landing/terms-content";
import { PT_BR_TERMS } from "@/features/landing/i18n/terms-pt-br";
import { getRequestLocale } from "@/lib/request-locale";

export function generateMetadata(): Promise<Metadata> {
  return pageMetadata("terms", "/terms");
}

export default async function TermsPage() {
  const locale = await getRequestLocale();
  const terms = locale === "pt-BR" ? PT_BR_TERMS : TERMS;
  return (
    <DocumentPage title={terms.title} meta={terms.meta} intro={terms.intro}>
      <DocumentSections sections={terms.sections} />
    </DocumentPage>
  );
}
