import type { ReactNode } from "react";
import { render } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { SITE_TITLE } from "@/platform/document-title";

vi.mock("./workspace-layout", () => ({
  WorkspaceLayout: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

import Layout, { metadata } from "./layout";

// The title sequence across real navigations is in e2e/navigation.spec.ts.
it("owns the only title of workspace routes and keeps it across pages (#14180)", () => {
  // `undefined` would inherit the root title, which Next.js re-inserts.
  expect(metadata.title).toBeNull();

  const params = Promise.resolve({ workspaceSlug: "acme" });
  const view = render(<Layout params={params}>issues</Layout>);
  const title = document.head.querySelector("title");
  expect(document.title).toBe(SITE_TITLE);

  document.title = "Issues | Multica";
  view.rerender(<Layout params={params}>agents</Layout>);

  expect(document.head.querySelectorAll("title")).toHaveLength(1);
  expect(document.head.querySelector("title")).toBe(title);
  expect(document.title).toBe("Issues | Multica");
});
