import type { Metadata } from "next";
import { SITE_TITLE } from "@/platform/document-title";
import { WorkspaceLayout } from "./workspace-layout";

/**
 * Next.js remounts route metadata on every navigation, so an inherited title
 * would put the site title back in the tab each time. Workspace routes emit
 * none and share the `<title>` below, which stays mounted between pages and is
 * the element `WorkspaceDocumentTitle` writes to.
 */
export const metadata: Metadata = { title: null };

export default function Layout({
  children,
  params,
}: {
  children: React.ReactNode;
  params: Promise<{ workspaceSlug: string }>;
}) {
  return (
    <>
      <title>{SITE_TITLE}</title>
      {/* Next.js derives these from the metadata title. */}
      <meta property="og:title" content={SITE_TITLE} />
      <meta name="twitter:title" content={SITE_TITLE} />
      <WorkspaceLayout params={params}>{children}</WorkspaceLayout>
    </>
  );
}
