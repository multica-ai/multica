import { expect, test } from "@playwright/test";

test("Chinese fallback does not inherit font-specific character variants", async ({
  page,
  context,
  baseURL,
}) => {
  await context.addCookies([
    { name: "multica-locale", value: "zh-Hans", url: baseURL! },
  ]);
  await page.route("**/api/config", (route) => route.fulfill({ json: {} }));
  await page.goto("/login");

  const title = page.getByText("登录 Multica", { exact: true });
  await expect(title).toBeVisible();
  // Raw OpenType cv* slots have different meanings in fallback fonts.
  // PingFang SC interprets Inter's cv08 as Traditional Chinese glyph forms.
  await expect(page.locator("html")).toHaveCSS("font-feature-settings", "normal");
  await expect(title).toHaveCSS("font-feature-settings", "normal");
  await expect(page.getByRole("button", { name: "继续", exact: true })).toHaveCSS(
    "font-feature-settings",
    "normal",
  );
});
