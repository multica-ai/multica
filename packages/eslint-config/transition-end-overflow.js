// Clearing a clip only in Motion's `transitionEnd` usually leaves the element
// clipped: `overflow` has no motion value to update by then, so Motion never
// renders the new one. `UI_CLIP_UNTIL_SETTLED` also puts `overflow` in the
// target, which creates that value (packages/ui/lib/motion.ts).
//
// Exported for `no-restricted-syntax`, whose options flat config replaces
// wholesale: a package that sets its own entries must list this one again.

export const NO_TRANSITION_END_OVERFLOW = {
  selector:
    "Property[key.name='transitionEnd'] > ObjectExpression > Property[key.name=/^overflow[XY]?$/]",
  message:
    "transitionEnd alone leaves overflow: hidden stuck after the animation. Spread UI_CLIP_UNTIL_SETTLED from @multica/ui/lib/motion into the animate target instead (packages/ui/docs/motion.md).",
};
