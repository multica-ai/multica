import assert from "node:assert/strict";
import { resolve } from "node:path";
import test from "node:test";
import { motionTokenViolations } from "./check-ui-motion-tokens.mjs";

const sampleFile = resolve(import.meta.dirname, "..", "packages/views/example.tsx");

test("accepts Multica's 4-tier numeric duration ladder and shared easing curves", () => {
  const source = `
    export function Demo() {
      return (
        <div className="transition-[opacity,scale] duration-150 ease-ui-out data-ending-style:duration-100 data-ending-style:ease-ui-in">
          <span className="transition-[height,opacity] duration-200 ease-ui-out" />
          <span className="transition-transform duration-260 ease-ui-spring" />
          <span className="transition-none duration-0 ease-linear" />
        </div>
      );
    }
  `;
  assert.deepEqual(motionTokenViolations(source, sampleFile), []);
});

test("flags off-ladder numeric, arbitrary, and uncompiled duration-ui-* utilities", () => {
  const source = `
    export function Demo() {
      return (
        <div className="transition-opacity duration-300 data-open:duration-[180ms] hover:duration-120 duration-ui-fast" />
      );
    }
  `;
  const violations = motionTokenViolations(source, sampleFile);
  assert.deepEqual(
    violations.map((v) => [v.kind, v.token]),
    [
      ["off-ladder-duration", "duration-300"],
      ["off-ladder-duration", "data-open:duration-[180ms]"],
      ["off-ladder-duration", "hover:duration-120"],
      ["off-ladder-duration", "duration-ui-fast"],
    ],
  );
});

test("flags raw CSS easings, arbitrary cubic-bezier easings, and shorthand transition/animation escapes", () => {
  const source = `
    export function Demo() {
      return (
        <div className="transition-transform duration-150 ease-out hover:ease-in-out ease-[cubic-bezier(0.1,0.3,0.2,1)] [transition:opacity_333ms_ease-out] [transition-duration:200ms] [transition-timing-function:cubic-bezier(0.23,1,0.32,1)] [animation:fade_300ms_ease]" />
      );
    }
  `;
  const violations = motionTokenViolations(source, sampleFile);
  assert.deepEqual(
    violations.map((v) => [v.kind, v.token]),
    [
      ["raw-easing", "ease-out"],
      ["raw-easing", "hover:ease-in-out"],
      ["arbitrary-easing", "ease-[cubic-bezier(0.1,0.3,0.2,1)]"],
      ["arbitrary-transition-timing", "[transition:opacity_333ms_ease-out]"],
      ["arbitrary-transition-timing", "[transition-duration:200ms]"],
      ["arbitrary-transition-timing", "[transition-timing-function:cubic-bezier(0.23,1,0.32,1)]"],
      ["arbitrary-transition-timing", "[animation:fade_300ms_ease]"],
    ],
  );
});

test("respects exact-file allowlist without leaking exceptions to other files", () => {
  const otpFile = resolve(import.meta.dirname, "..", "packages/ui/components/ui/input-otp.tsx");
  const source = `export const Caret = () => <div className="animate-caret-blink duration-1000" />;`;
  assert.deepEqual(motionTokenViolations(source, otpFile), []);
  assert.equal(motionTokenViolations(source, sampleFile).length, 1);
});

test("flags Motion transitionEnd overflow properties while ignoring comments and non-overflow keys", () => {
  const source = `
    // Avoid transitionEnd: { overflow: "visible" } on mixed JS + WAAPI tracks.
    export function Demo() {
      const ok = { transitionEnd: { display: "none" } };
      const bad = {
        opacity: 1,
        height: "auto",
        transitionEnd: { overflow: "visible", overflowX: "visible", overflowY: "visible" },
      };
      return <div data-ok={String(Boolean(ok && bad))} />;
    }
  `;
  const violations = motionTokenViolations(source, sampleFile);
  assert.deepEqual(
    violations.map((v) => [v.kind, v.token]),
    [
      ["transition-end-overflow", "transitionEnd.overflow"],
      ["transition-end-overflow", "transitionEnd.overflowX"],
      ["transition-end-overflow", "transitionEnd.overflowY"],
    ],
  );
});
