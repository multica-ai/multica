"use client"

import * as React from "react"
import { OTPInput, OTPInputContext } from "input-otp"
import { motion } from "motion/react"

import {
  UI_EASE_OUT,
  UI_MOTION_DURATION,
  UI_SPRING_SNAPPY,
} from "@multica/ui/lib/motion"
import { useUIReducedMotion } from "@multica/ui/lib/reduced-motion"
import { cn } from "@multica/ui/lib/utils"
import { MinusIcon } from "@multica/ui/icons"

const InputOTPFeedbackContext = React.createContext<{
  invalid: boolean
  shakeKey: number
}>({ invalid: false, shakeKey: 0 })

function InputOTP({
  className,
  containerClassName,
  invalidShakeKey = 0,
  ...props
}: React.ComponentProps<typeof OTPInput> & {
  containerClassName?: string
  /** Increment to replay the invalid shake on repeated wrong submissions. */
  invalidShakeKey?: number
}) {
  const invalid =
    props["aria-invalid"] === true || props["aria-invalid"] === "true"
  const feedback = React.useMemo(
    () => ({ invalid, shakeKey: invalidShakeKey }),
    [invalid, invalidShakeKey]
  )

  return (
    <InputOTPFeedbackContext value={feedback}>
      <OTPInput
        data-slot="input-otp"
        containerClassName={cn(
          "cn-input-otp flex items-center has-disabled:opacity-50",
          containerClassName
        )}
        spellCheck={false}
        className={cn("disabled:cursor-not-allowed", className)}
        {...props}
      />
    </InputOTPFeedbackContext>
  )
}

function InputOTPGroup({ className, ...props }: React.ComponentProps<"div">) {
  const { invalid, shakeKey } = React.use(InputOTPFeedbackContext)
  const reduceMotion = useUIReducedMotion()
  const [shaking, setShaking] = React.useState(false)
  const prevInvalidRef = React.useRef(invalid)
  const prevShakeKeyRef = React.useRef(shakeKey)

  React.useEffect(() => {
    const shakeKeyBumped = shakeKey !== prevShakeKeyRef.current && shakeKey > 0
    const becameInvalid = invalid && !prevInvalidRef.current
    prevShakeKeyRef.current = shakeKey
    prevInvalidRef.current = invalid

    if (reduceMotion || (!shakeKeyBumped && !becameInvalid)) return

    setShaking(true)
  }, [invalid, shakeKey, reduceMotion])

  const groupClassName = cn(
    "flex items-center rounded-lg has-aria-invalid:border-destructive has-aria-invalid:ring-3 has-aria-invalid:ring-destructive/20 dark:has-aria-invalid:ring-destructive/40",
    className
  )

  if (reduceMotion) {
    return (
      <div
        data-slot="input-otp-group"
        data-invalid={invalid ? "true" : undefined}
        className={groupClassName}
        {...props}
      />
    )
  }

  return (
    <motion.div
      data-slot="input-otp-group"
      data-invalid={invalid ? "true" : undefined}
      data-shaking={shaking ? "true" : undefined}
      animate={shaking ? { x: [0, -5, 5, -3, 2, 0] } : { x: 0 }}
      transition={{ duration: UI_MOTION_DURATION.standard, ease: UI_EASE_OUT }}
      onAnimationComplete={() => {
        if (shaking) setShaking(false)
      }}
      className={groupClassName}
      {...(props as Record<string, unknown>)}
    />
  )
}

function InputOTPSlot({
  index,
  className,
  "aria-invalid": ariaInvalidProp,
  ...props
}: React.ComponentProps<"div"> & {
  index: number
}) {
  const inputOTPContext = React.use(OTPInputContext)
  const { invalid } = React.use(InputOTPFeedbackContext)
  const reduceMotion = useUIReducedMotion()
  const { char, hasFakeCaret, isActive } = inputOTPContext?.slots[index] ?? {}
  const ariaInvalid = ariaInvalidProp ?? (invalid ? true : undefined)

  return (
    <div
      data-slot="input-otp-slot"
      data-active={isActive}
      aria-invalid={ariaInvalid}
      className={cn(
        "relative flex size-8 items-center justify-center border-y border-r border-input text-body tabular-nums transition-[border-color,box-shadow,background-color,color] duration-150 ease-ui-out outline-none first:rounded-l-lg first:border-l last:rounded-r-lg aria-invalid:border-destructive aria-invalid:bg-destructive/5 data-[active=true]:z-10 data-[active=true]:border-ring data-[active=true]:ring-3 data-[active=true]:ring-ring/50 data-[active=true]:aria-invalid:border-destructive data-[active=true]:aria-invalid:ring-destructive/20 dark:bg-input/30 dark:data-[active=true]:aria-invalid:ring-destructive/40 motion-reduce:transition-none",
        className
      )}
      {...props}
    >
      {char ? (
        <motion.span
          key={`${index}-${char}`}
          data-slot="input-otp-char"
          initial={reduceMotion ? false : { opacity: 0, scale: 0.72, y: 3 }}
          animate={{ opacity: 1, scale: 1, y: 0 }}
          transition={reduceMotion ? { duration: 0 } : UI_SPRING_SNAPPY}
          className="inline-block tabular-nums"
        >
          {char}
        </motion.span>
      ) : null}
      {hasFakeCaret && (
        <div className="pointer-events-none absolute inset-0 flex items-center justify-center">
          <div className="h-4 w-px animate-caret-blink bg-foreground duration-1000 motion-reduce:animate-none" />
        </div>
      )}
    </div>
  )
}

function InputOTPSeparator({ ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="input-otp-separator"
      className="flex items-center [&_svg:not([class*='size-'])]:size-4"
      role="separator"
      {...props}
    >
      <MinusIcon
      />
    </div>
  )
}

export { InputOTP, InputOTPGroup, InputOTPSlot, InputOTPSeparator }
