"use client";

import { useEffect } from "react";
import { captureSignupSource } from "@multica/core/analytics/signup-source";

/**
 * Records first-touch acquisition attribution (UTM, external referrer, landing
 * path) when a visitor enters via `/docs/*`, before they navigate to signup.
 */
export function SignupSourceCapture() {
  useEffect(() => {
    captureSignupSource();
  }, []);

  return null;
}
