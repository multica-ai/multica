"use client";

import { Fragment, type ReactNode } from "react";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { formatStripeMinorAmount, resolveStripeMinorAmount } from "./billing-format";

const TOKEN_START = "\uE000";
const TOKEN_END = "\uE001";

/** Sentinel placeholder passed into i18n strings before splicing in live NumberFlow nodes. */
export function flowToken(name: string): string {
  return `${TOKEN_START}${name}${TOKEN_END}`;
}

/**
 * Renders a localized string containing `flowToken(name)` placeholders,
 * replacing each placeholder with its corresponding React element while
 * preserving locale word order and spacing.
 */
export function LocalizedFlowText({
  text,
  slots,
}: {
  text: string;
  slots: Record<string, ReactNode>;
}) {
  const parts = text.split(/(\uE000[^\uE001]+\uE001)/g);
  return (
    <>
      {parts.map((part, index) => {
        if (part.startsWith(TOKEN_START) && part.endsWith(TOKEN_END)) {
          const name = part.slice(1, -1);
          if (name in slots) {
            return <Fragment key={`${name}-${index}`}>{slots[name]}</Fragment>;
          }
        }
        return part ? <Fragment key={index}>{part}</Fragment> : null;
      })}
    </>
  );
}

/**
 * Animates a Stripe minor-unit currency amount with `NumberFlow` using the
 * exact precision and currency formatting rules of `formatStripeMinorAmount`.
 */
export function StripeAmountFlow({
  amount,
  currency,
  locale,
  className,
}: {
  amount: number;
  currency: string;
  locale: string;
  className?: string;
}) {
  const resolved = resolveStripeMinorAmount(amount, currency);
  const formatted = formatStripeMinorAmount(amount, currency, locale);
  if (!resolved || formatted === null) return null;

  return (
    <NumberFlow
      value={resolved.value}
      locales={locale}
      format={resolved.format}
      aria-label={formatted}
      className={className}
    />
  );
}
