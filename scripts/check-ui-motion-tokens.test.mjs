import assert from "node:assert/strict";
import { resolve } from "node:path";
import test from "node:test";
import { motionTokenViolations } from "./check-ui-motion-tokens.mjs";

const sampleFile = resolve(import.meta.dirname, "..", "packages/views/example.tsx");

test("accepts Multica's 4-tier duration ladder and shared easing curves", () => {
  const source = `
    export function Demo() {
      return (
        <div className="transition-[opacity,scale] duration-150 ease-ui-out data-ending-style:duration-100 data-ending-style:ease-ui-in">
          <span className="transition-[height,opacity] duration-200 ease-ui-out" />
          <span className="transition-transform duration-260 ease-ui-spring" />
          <span className="transition-opacity duration-ui-micro duration-ui-fast duration-ui-standard duration-ui-narrative" />
          <span className="transition-none duration-0 ease-linear" />
        </div>
      );
    }
  `;
  assert.deepEqual(motionTokenViolations(source, sampleFile), []);
});

test("flags off-ladder numeric and arbitrary durations", () => {
  const source = `
    export function Demo() {
      return (
        <div className="transition-opacity duration-300 data-open:duration-[180ms] hover:duration-120" />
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
    ],
  );
});

test("flags raw CSS easing keywords and arbitrary transition timing", () => {
  const source = `
    export function Demo() {
      return (
        <div className="transition-transform duration-150 ease-out hover:ease-in-out [transition-duration:200ms] [transition-timing-function:cubic-bezier(0.23,1,0.32,1)]" />
      );
    }
  `;
  const violations = motionTokenViolations(source, sampleFile);
  assert.deepEqual(
    violations.map((v) => [v.kind, v.token]),
    [
      ["raw-easing", "ease-out"],
      ["raw-easing", "hover:ease-in-out"],
      ["arbitrary-transition-timing", "[transition-duration:200ms]"],
      ["arbitrary-transition-timing", "[transition-timing-function:cubic-bezier(0.23,1,0.32,1)]"],
    ],
  );
});

test("respects exact-file allowlist without leaking exceptions to other files", () => {
  const otpFile = resolve(import.meta.dirname, "..", "packages/ui/components/ui/input-otp.tsx");
  const source = `export const Caret = () => <div className="animate-caret-blink duration-1000" />;`;
  assert.deepEqual(motionTokenViolations(source, otpFile), []);
  assert.equal(motionTokenViolations(source, sampleFile).length, 1);
});
