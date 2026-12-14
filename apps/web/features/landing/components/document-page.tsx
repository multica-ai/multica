"use client";

import type { ReactNode } from "react";
import { SiteHeader } from "../site/site-header";
import { SiteFooter } from "../site/site-footer";
import { InlineLinks } from "./inline-links";
import type { DocumentBlocks, DocumentSection } from "../i18n";

const BODY_TEXT = "text-body-lg leading-[1.8] text-[#0a0d12]/70";
const LIST = "list-disc space-y-2 pl-5 marker:text-[#0a0d12]/30";

// Shared shell for long-form pages (licensing, privacy, terms): same reading
// column and type scale as the About page.
export function DocumentPage({
  title,
  meta,
  intro,
  children,
}: {
  title: string;
  meta?: string;
  intro: string[] | DocumentBlocks;
  children: ReactNode;
}) {
  const { paragraphs, bullets, closing } = Array.isArray(intro)
    ? { paragraphs: intro }
    : intro;
  return (
    <>
      <SiteHeader />
      <main className="bg-white text-[#0a0d12]">
        <article className="mx-auto max-w-[720px] px-4 py-16 sm:px-6 sm:py-20 lg:py-24">
          <h1 className="font-site-display text-site-heading">
            {title}
          </h1>
          {meta && (
            <p className="mt-4 text-label text-[#0a0d12]/40">{meta}</p>
          )}
          <div className={`mt-8 space-y-5 ${BODY_TEXT}`}>
            {paragraphs?.map((p, i) => (
              <p key={i}>
                <InlineLinks text={p} />
              </p>
            ))}
            {bullets && (
              <ul className={LIST}>
                {bullets.map((b, i) => (
                  <li key={i}>
                    <InlineLinks text={b} />
                  </li>
                ))}
              </ul>
            )}
            {closing?.map((p, i) => (
              <p key={i}>
                <InlineLinks text={p} />
              </p>
            ))}
          </div>
          {children}
        </article>
      </main>
      <SiteFooter />
    </>
  );
}

const HEADING_LEVELS = [
  { tag: "h2", section: "mt-12", heading: "text-title" },
  { tag: "h3", section: "mt-10", heading: "text-title-sm" },
  { tag: "h4", section: "mt-8", heading: "text-body-lg" },
] as const;

export function DocumentSections({
  sections,
  depth = 0,
}: {
  sections: DocumentSection[];
  depth?: number;
}) {
  const level = HEADING_LEVELS[Math.min(depth, HEADING_LEVELS.length - 1)]!;
  const Heading = level.tag;
  return sections.map((section) => (
    <section key={section.heading} className={level.section}>
      <Heading
        className={`${level.heading} font-semibold leading-snug text-[#0a0d12]`}
      >
        {section.heading}
      </Heading>
      {section.paragraphs?.map((p, i) => (
        <p key={i} className={`mt-4 ${BODY_TEXT}`}>
          <InlineLinks text={p} />
        </p>
      ))}
      {section.bullets && (
        <ul className={`mt-4 ${LIST} ${BODY_TEXT}`}>
          {section.bullets.map((b, i) => (
            <li key={i}>
              <InlineLinks text={b} />
            </li>
          ))}
        </ul>
      )}
      {section.closing?.map((p, i) => (
        <p key={i} className={`mt-4 ${BODY_TEXT}`}>
          <InlineLinks text={p} />
        </p>
      ))}
      {section.subsections && (
        <DocumentSections sections={section.subsections} depth={depth + 1} />
      )}
    </section>
  ));
}
