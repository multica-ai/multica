"use client";

import localeResources from "@multica/views/locales/de";
import type { LocaleBundleProps } from "../locale-bundle";

const resources = { de: localeResources };

export default function Bundle({ children }: LocaleBundleProps) {
  return <>{children(resources)}</>;
}
