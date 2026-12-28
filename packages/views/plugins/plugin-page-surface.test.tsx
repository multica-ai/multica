import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import enIssues from "../locales/en/issues.json";
import enSettings from "../locales/en/settings.json";

const data = vi.hoisted(() => ({
  installed: { plugins: [] as Array<Record<string, unknown>> },
  launch: {
    url: "https://plugin-content.example.test/plugin-surfaces/opaque",
    bridge_token: "single-use-proof",
    version: "1.0.0",
    digest: "abc",
  } as Record<string, unknown> | null,
  flagEnabled: true,
  desktop: false,
  pathname: "/acme/issues",
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey?: readonly unknown[] }) =>
    options?.queryKey?.[0] === "surface"
      ? { data: data.launch, isPending: false, isError: data.launch === null }
      : { data: data.installed, isLoading: false, isError: false },
}));
vi.mock("@multica/core/plugins", () => ({
  pluginInstallationsOptions: () => ({ queryKey: ["plugins"] }),
  pluginSurfaceLaunchOptions: () => ({ queryKey: ["surface"] }),
}));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "workspace-1", name: "Acme", slug: "acme" }),
  useWorkspaceSlug: () => "acme",
  pluginPagePath: (slug: string, key: string, surface: string) =>
    `/${slug}/plugins/${key}/${surface}`,
}));
vi.mock("@multica/core/config", () => ({ useFeatureEnabled: () => data.flagEnabled }));
vi.mock("../platform/local-directory", () => ({ isDesktopShell: () => data.desktop }));
vi.mock("../navigation", () => ({
  useNavigation: () => ({ pathname: data.pathname }),
  AppLink: ({ href, children, ...props }: { href: string; children?: ReactNode }) => (
    <a href={href} {...props}>{children}</a>
  ),
}));

import {
  PluginPageSurface,
  collectPluginPageTargets,
  pluginPageTargetFor,
} from "./plugin-page-surface";
import { PluginPageSidebarSection } from "./plugin-page-sidebar-section";

const TEST_RESOURCES = { en: { issues: enIssues, settings: enSettings } };

function Wrapper({ children }: { children: ReactNode }) {
  return <I18nProvider locale="en" resources={TEST_RESOURCES}>{children}</I18nProvider>;
}

function installation(overrides: Record<string, unknown> = {}) {
  return {
    id: "installation-1",
    plugin_key: "com.example.hello",
    name: "Hello Plugin",
    version: "1.0.0",
    package_version_id: "version-1",
    enabled: true,
    granted_scopes: ["issues:read"],
    config_schema: [],
    config: {},
    configured_secrets: [],
    surfaces: [{ key: "dashboard", type: "page", name: "Dashboard", entry: "ui/main.js", platforms: [] }],
    hooks: [],
    resources: [],
    created_at: "",
    updated_at: "",
    ...overrides,
  };
}

describe("plugin page surface helpers", () => {
  it("collects only enabled page surfaces on the current platform", () => {
    const installations = [
      installation(),
      installation({ id: "disabled", enabled: false }),
      installation({
        id: "desktop-only",
        surfaces: [{ key: "desk", type: "page", name: "Desk", entry: "ui/main.js", platforms: ["desktop"] }],
      }),
      installation({
        id: "web-only",
        surfaces: [{ key: "web", type: "page", name: "Web", entry: "ui/main.js", platforms: ["web"] }],
      }),
      installation({
        id: "panel",
        surfaces: [{ key: "panel", type: "issue_panel", name: "Panel", entry: "ui/main.js" }],
      }),
    ];
    expect(collectPluginPageTargets(installations, "web").map((t) => t.surface.key)).toEqual([
      "dashboard",
      "web",
    ]);
    expect(collectPluginPageTargets(installations, "desktop").map((t) => t.surface.key)).toEqual([
      "dashboard",
      "desk",
    ]);
  });

  it("resolves one surface by plugin key and surface key", () => {
    expect(pluginPageTargetFor([installation()], "com.example.hello", "dashboard", "web")?.surface.name)
      .toBe("Dashboard");
    expect(pluginPageTargetFor([installation()], "other.plugin", "dashboard", "web")).toBeNull();
  });
});

describe("PluginPageSidebarSection", () => {
  beforeEach(() => {
    data.installed.plugins = [];
    data.flagEnabled = true;
    data.desktop = false;
    data.pathname = "/acme/issues";
  });

  it("lists enabled page surfaces with links to their workspace routes", () => {
    data.installed.plugins = [installation()];
    render(<PluginPageSidebarSection />, { wrapper: Wrapper });
    expect(screen.getByRole("link", { name: "Dashboard" })).toHaveAttribute(
      "href",
      "/acme/plugins/com.example.hello/dashboard",
    );
  });

  it("marks the active surface and hides disabled or excluded ones", () => {
    data.pathname = "/acme/plugins/com.example.hello/dashboard";
    data.installed.plugins = [
      installation(),
      installation({ id: "disabled", enabled: false }),
      installation({
        id: "desktop-only",
        plugin_key: "com.example.desktop",
        surfaces: [{ key: "desk", type: "page", name: "Desk", entry: "ui/main.js", platforms: ["desktop"] }],
      }),
    ];
    render(<PluginPageSidebarSection />, { wrapper: Wrapper });
    const link = screen.getByRole("link", { name: "Dashboard" });
    expect(link).toHaveAttribute("aria-current", "page");
    expect(screen.queryByRole("link", { name: "Desk" })).not.toBeInTheDocument();
  });

  it("renders nothing when the feature flag is off", () => {
    data.flagEnabled = false;
    data.installed.plugins = [installation()];
    const { container } = render(<PluginPageSidebarSection />, { wrapper: Wrapper });
    expect(container).toBeEmptyDOMElement();
  });
});

describe("PluginPageSurface", () => {
  beforeEach(() => {
    data.installed.plugins = [installation()];
    data.launch = {
      url: "https://plugin-content.example.test/plugin-surfaces/opaque",
      bridge_token: "single-use-proof",
      version: "1.0.0",
      digest: "abc",
    };
    data.flagEnabled = true;
    data.desktop = false;
  });

  it("mounts the same opaque nested frame used by panel surfaces", () => {
    render(<PluginPageSurface wsId="workspace-1" pluginKey="com.example.hello" surfaceKey="dashboard" />, {
      wrapper: Wrapper,
    });
    const frame = screen.getByTitle("Hello Plugin — Dashboard");
    expect(frame).toHaveAttribute("sandbox", "allow-scripts allow-same-origin");
    const srcdoc = frame.getAttribute("srcdoc") ?? "";
    expect(srcdoc).toContain('child.setAttribute("sandbox", "allow-scripts")');
    expect(srcdoc).not.toContain('child.setAttribute("sandbox", "allow-scripts allow-same-origin")');
  });

  it("does not mount a frame for a disabled installation or unknown surface", () => {
    data.installed.plugins = [installation({ enabled: false })];
    render(<PluginPageSurface wsId="workspace-1" pluginKey="com.example.hello" surfaceKey="dashboard" />, {
      wrapper: Wrapper,
    });
    expect(screen.queryByTitle("Hello Plugin — Dashboard")).not.toBeInTheDocument();
  });
});
