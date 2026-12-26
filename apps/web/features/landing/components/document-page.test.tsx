import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { DocumentSections } from "./document-page";

describe("DocumentSections", () => {
  it("renders closing text after the list and nests subsections one level down", () => {
    const { container } = render(
      <DocumentSections
        sections={[
          {
            heading: "2. Use",
            subsections: [
              {
                heading: "2.3 Governance",
                paragraphs: ["Owners are responsible for:"],
                bullets: ["managing members."],
                closing: ["The Owner is responsible."],
                subsections: [{ heading: "Exception", paragraphs: ["Nested text."] }],
              },
            ],
          },
        ]}
      />,
    );

    expect(screen.getByRole("heading", { level: 2, name: "2. Use" })).toBeTruthy();
    expect(screen.getByRole("heading", { level: 3, name: "2.3 Governance" })).toBeTruthy();
    expect(screen.getByRole("heading", { level: 4, name: "Exception" })).toBeTruthy();
    const order = [...container.querySelectorAll("p, li")].map((node) => node.textContent);
    expect(order).toEqual([
      "Owners are responsible for:",
      "managing members.",
      "The Owner is responsible.",
      "Nested text.",
    ]);
  });
});
