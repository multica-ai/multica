import * as React from "react";
import { Pressable, type PressableProps } from "react-native";
import { cn } from "@/lib/utils";
import { continuousCorners } from "@/lib/radius";

const CardPressable = React.forwardRef<
  React.ComponentRef<typeof Pressable>,
  PressableProps & { className?: string; children?: React.ReactNode }
>(({ className, children, style, ...props }, ref) => (
  <Pressable
    ref={ref}
    className={cn(
      "rounded-xl border border-border bg-card p-4 active:bg-secondary",
      className,
    )}
    style={
      typeof style === "function"
        ? (state) => [continuousCorners, style(state)]
        : [continuousCorners, style]
    }
    {...props}
  >
    {children as React.ReactNode}
  </Pressable>
));
CardPressable.displayName = "CardPressable";

export { CardPressable };
