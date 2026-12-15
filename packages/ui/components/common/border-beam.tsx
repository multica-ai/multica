interface BorderBeamProps {
  /**
   * `"rainbow"` keeps the multi-hue highlight for promotional CTAs;
   * `"brand"` follows `--brand` on a slower, quieter sweep over a hairline
   * track for live status chips.
   */
  variant?: "rainbow" | "brand";
}

/**
 * Decorative highlight that sweeps around the host's rounded border. Render it
 * as a child of a positioned (`relative`), rounded host; the ring inherits the
 * host's border radius.
 */
export function BorderBeam({ variant = "rainbow" }: BorderBeamProps) {
  return (
    <span
      className="border-beam-ring"
      data-variant={variant === "brand" ? "brand" : undefined}
      aria-hidden="true"
    >
      <span className="border-beam-light" />
    </span>
  );
}
