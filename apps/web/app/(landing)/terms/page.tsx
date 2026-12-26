import type { Metadata } from "next";
import { pageMetadata } from "@/features/landing/utils/page-metadata";
import { DocumentPage, DocumentSections } from "@/features/landing/components/document-page";
import { TERMS } from "@/features/landing/terms-content";

export function generateMetadata(): Promise<Metadata> {
  return pageMetadata("terms", "/terms");
}

export default function TermsPage() {
  return (
    <DocumentPage title={TERMS.title} meta={TERMS.meta} intro={TERMS.intro}>
      <DocumentSections sections={TERMS.sections} />
    </DocumentPage>
  );
}
