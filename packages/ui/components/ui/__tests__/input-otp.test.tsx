import { act, render } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ReducedMotionProvider } from "../../../lib/reduced-motion"
import { InputOTP, InputOTPGroup, InputOTPSlot } from "../input-otp"

describe("InputOTP motion & invalid feedback", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] })
  })

  afterEach(() => {
    // input-otp schedules selection updates that can outlive jsdom.
    try {
      act(() => {
        vi.runOnlyPendingTimers()
      })
    } finally {
      vi.useRealTimers()
    }
  })

  it("renders animated digit slots and propagates aria-invalid to every slot", () => {
    const { container, rerender } = render(
      <InputOTP maxLength={4} value="12" aria-invalid={false}>
        <InputOTPGroup>
          <InputOTPSlot index={0} />
          <InputOTPSlot index={1} />
          <InputOTPSlot index={2} />
          <InputOTPSlot index={3} />
        </InputOTPGroup>
      </InputOTP>,
    )

    const chars = container.querySelectorAll("[data-slot='input-otp-char']")
    expect(chars).toHaveLength(2)
    expect(chars[0]?.textContent).toBe("1")
    expect(chars[1]?.textContent).toBe("2")

    const slots = container.querySelectorAll("[data-slot='input-otp-slot']")
    expect(slots).toHaveLength(4)
    for (const slot of slots) {
      expect(slot).not.toHaveAttribute("aria-invalid")
    }

    rerender(
      <InputOTP maxLength={4} value="1234" aria-invalid={true} invalidShakeKey={1}>
        <InputOTPGroup>
          <InputOTPSlot index={0} />
          <InputOTPSlot index={1} />
          <InputOTPSlot index={2} />
          <InputOTPSlot index={3} />
        </InputOTPGroup>
      </InputOTP>,
    )

    const group = container.querySelector("[data-slot='input-otp-group']")
    expect(group).toHaveAttribute("data-invalid", "true")
    expect(group).toHaveAttribute("data-shaking", "true")
    for (const slot of container.querySelectorAll("[data-slot='input-otp-slot']")) {
      expect(slot).toHaveAttribute("aria-invalid", "true")
    }
  })

  it("skips shake motion under ReducedMotionProvider while preserving aria-invalid", () => {
    const { container } = render(
      <ReducedMotionProvider value={true}>
        <InputOTP maxLength={4} value="1234" aria-invalid={true} invalidShakeKey={1}>
          <InputOTPGroup>
            <InputOTPSlot index={0} />
            <InputOTPSlot index={1} />
            <InputOTPSlot index={2} />
            <InputOTPSlot index={3} />
          </InputOTPGroup>
        </InputOTP>
      </ReducedMotionProvider>,
    )

    const group = container.querySelector("[data-slot='input-otp-group']")
    expect(group).toHaveAttribute("data-invalid", "true")
    expect(group).not.toHaveAttribute("data-shaking")
    for (const slot of container.querySelectorAll("[data-slot='input-otp-slot']")) {
      expect(slot).toHaveAttribute("aria-invalid", "true")
    }
  })
})
