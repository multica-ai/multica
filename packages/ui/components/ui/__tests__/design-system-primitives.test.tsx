import { cleanup, render, screen } from "@testing-library/react"
import { afterEach, describe, expect, it } from "vitest"

import { Badge, badgeVariants } from "../badge"
import { buttonVariants } from "../button"
import { Card, CardContent, CardHeader, CardTitle } from "../card"
import { Checkbox } from "../checkbox"
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "../empty"
import { Input } from "../input"
import { Select, SelectTrigger, SelectValue } from "../select"
import { Slider } from "../slider"
import { Switch } from "../switch"
import { Tabs, TabsList, TabsTrigger } from "../tabs"
import { Textarea } from "../textarea"
import { Toggle } from "../toggle"

afterEach(cleanup)

describe("Badge semantic tones, status dots, live halo, and count pills", () => {
  it("supports all 6 semantic soft tones alongside existing variants", () => {
    const tones = {
      neutral: ["bg-muted", "text-muted-foreground"],
      info: ["bg-info-soft", "text-info"],
      success: ["bg-success-soft", "text-success"],
      warning: ["bg-warning-soft", "text-warning"],
      destructive: ["bg-destructive-soft", "text-destructive"],
      category: ["bg-category-soft", "text-category"],
    } as const

    for (const [variant, expected] of Object.entries(tones)) {
      const cls = badgeVariants({
        variant: variant as keyof typeof tones,
      }).split(/\s+/)
      for (const token of expected) {
        expect(cls, `variant="${variant}" missing ${token}`).toContain(token)
      }
    }
  })

  it("renders leading status dot and reduced-motion-safe live halo", () => {
    const { rerender } = render(
      <Badge variant="success" dot>
        Online
      </Badge>
    )
    const dot = document.querySelector("[data-slot='badge-dot']")
    expect(dot).not.toBeNull()
    expect(dot?.getAttribute("data-live")).toBeNull()
    expect(document.querySelector(".animate-badge-live")).toBeNull()

    rerender(
      <Badge variant="info" live>
        Running
      </Badge>
    )
    const liveDot = document.querySelector("[data-slot='badge-dot']")
    expect(liveDot?.getAttribute("data-live")).toBe("")
    expect(document.querySelector(".animate-badge-live")).not.toBeNull()
  })

  it("renders compact round count pills and clamps above max", () => {
    const { rerender } = render(<Badge variant="info" count={7} />)
    const badge = document.querySelector("[data-slot='badge']")
    expect(badge?.textContent).toBe("7")
    expect(badge?.className).toContain("rounded-full")

    rerender(<Badge variant="destructive" count={142} max={99} />)
    expect(document.querySelector("[data-slot='badge']")?.textContent).toBe(
      "99+"
    )
  })
})

describe("Card interactive and selected states", () => {
  it("sets interactive and quiet neutral selected data attributes and classes", () => {
    render(
      <Card interactive selected>
        <CardHeader>
          <CardTitle>Design System</CardTitle>
        </CardHeader>
        <CardContent>Details</CardContent>
      </Card>
    )
    const card = document.querySelector("[data-slot='card']")
    expect(card?.getAttribute("data-interactive")).toBe("")
    expect(card?.getAttribute("data-selected")).toBe("")
    expect(card?.className).toContain("cursor-pointer")
    expect(card?.className).toContain("bg-surface-selected/70")
    expect(card?.className).not.toContain("ring-brand")
  })
})

describe("Empty bare and framed variants", () => {
  it("preserves data-variant='page' theme anchor while supporting framed sections", () => {
    render(
      <Empty framed>
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <span aria-hidden="true">*</span>
          </EmptyMedia>
          <EmptyTitle>No schedules yet</EmptyTitle>
          <EmptyDescription>Create one to run on a cadence.</EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
    const empty = document.querySelector("[data-slot='empty']")
    expect(empty?.getAttribute("data-mc")).toBe("empty-state")
    expect(empty?.getAttribute("data-variant")).toBe("page")
    expect(empty?.getAttribute("data-framed")).toBe("")
    expect(empty?.className).toContain("border-dashed")

    const iconTile = document.querySelector("[data-slot='empty-icon']")
    expect(iconTile?.className).toContain("bg-surface")
    expect(iconTile?.className).toContain("shadow-surface")
    expect(screen.getByText("No schedules yet")).toBeTruthy()
  })
})

describe("Unified keyboard focus ring contract", () => {
  it("applies the single solid outline focus contract on interactive controls", () => {
    render(
      <>
        <Checkbox aria-label="Agree" />
        <Slider aria-label="Volume" defaultValue={[50]} />
        <Switch aria-label="Enable" />
        <Toggle aria-label="Bold">B</Toggle>
        <Tabs defaultValue="a">
          <TabsList>
            <TabsTrigger value="a">Tab A</TabsTrigger>
          </TabsList>
        </Tabs>
      </>
    )

    const buttonClasses = buttonVariants().split(/\s+/)
    expect(buttonClasses).toContain("focus-visible:outline-2")
    expect(buttonClasses).toContain("focus-visible:outline-solid")
    expect(buttonClasses).toContain("focus-visible:outline-ring")
    expect(buttonClasses).not.toContain("focus-visible:ring-3")

    for (const slot of [
      "checkbox",
      "slider-thumb",
      "switch",
      "toggle",
      "tabs-trigger",
    ]) {
      const cls = (
        document.querySelector(`[data-slot='${slot}']`)?.getAttribute("class") ??
        ""
      ).split(/\s+/)
      expect(cls, `${slot} missing focus-visible:outline-2`).toContain(
        "focus-visible:outline-2"
      )
      expect(cls, `${slot} missing focus-visible:outline-solid`).toContain(
        "focus-visible:outline-solid"
      )
      expect(cls, `${slot} missing focus-visible:outline-offset-2`).toContain(
        "focus-visible:outline-offset-2"
      )
      expect(cls, `${slot} missing focus-visible:outline-ring`).toContain(
        "focus-visible:outline-ring"
      )
    }
  })

  it("uses crisp border-strengthening focus on text and select inputs", () => {
    render(
      <>
        <Input aria-label="Name" />
        <Textarea aria-label="Bio" />
        <Select items={{ a: "Alpha" }} value="a">
          <SelectTrigger>
            <SelectValue />
          </SelectTrigger>
        </Select>
      </>
    )

    for (const slot of ["input", "textarea", "select-trigger"]) {
      const cls = (
        document.querySelector(`[data-slot='${slot}']`)?.getAttribute("class") ??
        ""
      ).split(/\s+/)
      expect(cls).toContain("focus-visible:border-ring")
      expect(cls).toContain("focus-visible:ring-1")
      expect(cls).toContain("focus-visible:ring-ring")
      expect(cls).not.toContain("focus-visible:ring-3")
    }
  })
})
