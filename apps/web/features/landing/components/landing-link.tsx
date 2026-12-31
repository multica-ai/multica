"use client";

import NextLink from "next/link";
import type { ComponentProps } from "react";
import { localizeHref } from "@/lib/landing-locale-path";
import { useOptionalLocale } from "../i18n/context";

export default function Link({ href, ...props }: ComponentProps<"a"> & { href: string }) {
  const locale = useOptionalLocale();
  // The docs app shares our origin but not our router or its prefetched data.
  if (/^\/docs(?:[/?#]|$)/.test(href)) {
    return <a href={href} {...props} />;
  }
  return <NextLink href={locale ? localizeHref(locale, href) : href} {...props} />;
}
