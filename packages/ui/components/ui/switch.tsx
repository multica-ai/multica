"use client"

import { Switch as SwitchPrimitive } from "@base-ui/react/switch"

import { cn } from "@multica/ui/lib/utils"

function Switch({
  className,
  size = "default",
  ...props
}: SwitchPrimitive.Root.Props & {
  size?: "sm" | "default"
}) {
  return (
    <SwitchPrimitive.Root
      data-slot="switch"
      data-size={size}
      className={cn(
        "peer group/switch relative inline-flex shrink-0 items-center rounded-full border border-switch-border transition-[background-color,border-color,box-shadow] duration-150 ease-ui-out outline-none after:absolute after:-inset-x-3 after:-inset-y-2 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring aria-invalid:border-destructive aria-invalid:ring-1 aria-invalid:ring-destructive/40 data-[size=default]:h-[18.4px] data-[size=default]:w-[32px] data-[size=sm]:h-[14px] data-[size=sm]:w-[24px] dark:aria-invalid:border-destructive/50 dark:aria-invalid:ring-destructive/50 data-checked:bg-switch-checked data-unchecked:bg-switch-unchecked dark:data-unchecked:bg-switch-unchecked-dark data-disabled:cursor-not-allowed data-disabled:opacity-50 motion-reduce:transition-none",
        className
      )}
      {...props}
    >
      <SwitchPrimitive.Thumb
        data-slot="switch-thumb"
        className="pointer-events-none block rounded-full ring-0 transition-[translate,scale,background-color] duration-150 ease-ui-out motion-reduce:transition-none group-data-[size=default]/switch:size-4 group-data-[size=sm]/switch:size-3 data-unchecked:origin-left data-checked:origin-right group-active/switch:scale-x-110 group-active/switch:scale-y-95 group-data-disabled/switch:scale-100 motion-reduce:group-active/switch:scale-100 group-data-[size=default]/switch:data-checked:translate-x-[calc(100%-2px)] group-data-[size=sm]/switch:data-checked:translate-x-[calc(100%-2px)] data-checked:bg-switch-checked-thumb dark:data-checked:bg-switch-checked-thumb-dark group-data-[size=default]/switch:data-unchecked:translate-x-0 group-data-[size=sm]/switch:data-unchecked:translate-x-0 data-unchecked:bg-switch-unchecked-thumb dark:data-unchecked:bg-switch-unchecked-thumb-dark"
      />
    </SwitchPrimitive.Root>
  )
}

export { Switch }
