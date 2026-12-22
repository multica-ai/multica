import { StrictMode } from "react";
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { GrabPayload, PageAnnotation } from "@shared/element-grab/grab-types";
import { useAnnotationStore } from "@/stores/annotation-store";
import { PagePreview } from "./page-preview";

const { tray } = vi.hoisted(() => ({ tray: vi.fn() }));

vi.mock("@multica/views/i18n", () => ({
  useT: () => ({ t: () => "Preview" }),
}));

vi.mock("./annotation-tray", () => ({
  AnnotationTray: (props: { annotations: PageAnnotation[] }) => {
    tray(props);
    return <div data-testid="annotations">{props.annotations.map((a) => a.payload.target.tagName).join(",")}</div>;
  },
}));

function annotation(overrides: Partial<PageAnnotation> = {}): PageAnnotation {
  const payload: GrabPayload = {
    page: {
      sanitizedUrl: "https://app.example.com/dashboard",
      title: "Dashboard",
      viewportWidth: 1200,
      viewportHeight: 800,
      scrollX: 0,
      scrollY: 0,
      devicePixelRatio: 2,
      capturedAt: "2026-01-01T00:00:00.000Z",
    },
    target: {
      tagName: "button",
      selector: "main > button#save",
      textSnippet: "Save",
      htmlSnippet: '<button id="save">Save</button>',
      attributes: { id: "save" },
      accessibility: { role: "button", accessibleName: "Save", ariaLabel: null, ariaLabelledBy: null },
      rectViewport: { x: 0, y: 0, width: 80, height: 30 },
      rectPage: { x: 0, y: 0, width: 80, height: 30 },
      computedStyles: {
        display: "inline-flex",
        position: "static",
        width: "80px",
        height: "30px",
        margin: "0px",
        padding: "4px 8px",
        color: "rgb(255, 255, 255)",
        backgroundColor: "rgb(37, 99, 235)",
        border: "0px none rgb(0, 0, 0)",
        borderRadius: "6px",
        fontFamily: "Inter",
        fontSize: "14px",
        fontWeight: "500",
        lineHeight: "normal",
        textAlign: "center",
        zIndex: "auto",
      },
      reactComponents: "<Dashboard> <SaveButton>",
      sourceFile: "src/dashboard.tsx:88:4",
    },
    nearbyText: ["Cancel"],
    ancestorPath: ["html", "body", "main", "button#save"],
  };
  return {
    id: "a1",
    note: "Adjust spacing",
    tabId: "t1",
    createdAt: "2026-01-01T00:00:00.000Z",
    payload,
    screenshot: null,
    ...overrides,
  };
}

beforeEach(() => {
  useAnnotationStore.setState({ annotations: [] });
  tray.mockClear();
});

afterEach(() => {
  cleanup();
  useAnnotationStore.setState({ annotations: [] });
});

describe("PagePreview annotation subscription", () => {
  it("mounts with an empty selection and tolerates unrelated tab updates", () => {
    const view = render(<StrictMode><PagePreview tabId="t1" issueId="issue1" /></StrictMode>);
    expect(screen.getByRole("textbox")).toBeInTheDocument();
    expect(screen.getAllByRole("button")).toHaveLength(5);
    act(() => useAnnotationStore.setState({ annotations: [annotation({ tabId: "other" })] }));
    view.rerender(<StrictMode><PagePreview tabId="t1" issueId="issue1" /></StrictMode>);
    expect(screen.getByRole("textbox")).toBeInTheDocument();
    expect(tray).not.toHaveBeenCalled();
  });

  it("keeps the preview free of annotation editors across draft changes and tab switches", () => {
    const selected = annotation();
    useAnnotationStore.setState({ annotations: [selected] });
    const view = render(<PagePreview tabId="t1" issueId="issue1" />);
    act(() => useAnnotationStore.setState({
      annotations: [selected, annotation({ id: "other", tabId: "t2" })],
    }));
    view.rerender(<PagePreview tabId="t1" issueId="issue1" />);
    expect(tray).not.toHaveBeenCalled();

    view.rerender(<PagePreview tabId="t2" issueId="issue2" />);
    expect(screen.queryByTestId("annotations")).not.toBeInTheDocument();
    act(() => useAnnotationStore.getState().removeTab("t2"));
    expect(screen.queryByTestId("annotations")).not.toBeInTheDocument();
    expect(screen.getByRole("textbox")).toBeInTheDocument();
  });
});
