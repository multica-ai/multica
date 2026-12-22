"use client";

import { useEffect, useRef, useState } from "react";
import { captureEvent } from "@multica/core/analytics";
import { Bot, Check, Minus, Plus, Server, Shield, Users } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useLocale } from "../i18n";
import type { CardPricingPlanId, PricingCell, PricingDict, PricingPlanId } from "../i18n/types";
import { ActionLink, Container, Eyebrow, focusRing, Section, SectionHeader, SiteTextLink } from "./primitives";
import { CtaBand, SitePage } from "./site-page";

type BillingPeriod = "year" | "month";

/** Last day to subscribe yearly with the first-year discount; set from the launch date. */
const LAUNCH_OFFER_ENDS = "2027-01-31";
const FIRST_YEAR_RATE = 0.7;

const CARD_PLAN_IDS: CardPricingPlanId[] = ["free", "pro", "business", "scale"];
const TABLE_PLAN_IDS: PricingPlanId[] = ["free", "pro", "business", "scale", "enterprise"];
const TEAM_SIZE_PRESETS = [1, 5, 10, 20, 30, 50] as const;
const MIN_TEAM_SIZE = 1;
const MAX_TEAM_SIZE = 999;

/** USD per member per month. */
const SEAT_PRICES: Record<"pro" | "business", Record<BillingPeriod, number>> = {
  pro: { year: 12, month: 15 },
  business: { year: 24, month: 30 },
};

/** USD per workspace per month, flat regardless of headcount. */
const FLAT_PRICES: Record<"scale", Record<BillingPeriod, number>> = {
  scale: { year: 299, month: 375 },
};

const CTA_HREF: Record<CardPricingPlanId, string> = {
  free: "/login",
  pro: "/login",
  business: "/login",
  scale: "/login",
};

function usd(amount: number) {
  const rounded = Math.round(amount * 100) / 100;
  const formatted = Number.isInteger(rounded)
    ? rounded.toLocaleString("en-US")
    : rounded.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  return `$${formatted}`;
}

function clampTeamSize(value: number) {
  if (!Number.isFinite(value)) return MIN_TEAM_SIZE;
  return Math.max(MIN_TEAM_SIZE, Math.min(MAX_TEAM_SIZE, Math.floor(value)));
}

function fill(template: string, values: Record<string, string>) {
  return template.replace(/\{(\w+)\}/g, (match, key: string) => values[key] ?? match);
}

/**
 * Compares Business vs Scale totals from live prices rather than hardcoding a
 * headcount cutoff. Pro shows its total price but never takes the highlight.
 */
function featuredPlanFor(period: BillingPeriod, teamSize: number): "business" | "scale" {
  const businessTotal = SEAT_PRICES.business[period] * teamSize;
  const scaleTotal = FLAT_PRICES.scale[period];
  return scaleTotal < businessTotal ? "scale" : "business";
}

function LaunchOffer({ t, date }: { t: PricingDict; date: string }) {
  return (
    <p className="inline-flex items-center gap-2 rounded-full bg-site-inverse py-1 pr-3.5 pl-1 text-site-small text-site-inverse-ink">
      <span className="shrink-0 rounded-full bg-site-canvas px-2 py-0.5 font-site-mono text-[0.6875rem] leading-4 tracking-wider text-site-ink uppercase">
        {t.launchOffer.badge}
      </span>
      {fill(t.launchOffer.text, { date })}
    </p>
  );
}

function BillingToggle({
  t,
  period,
  onChange,
}: {
  t: PricingDict;
  period: BillingPeriod;
  onChange: (period: BillingPeriod) => void;
}) {
  return (
    <div
      role="radiogroup"
      aria-label={t.billing.label}
      className="inline-flex items-center gap-1 rounded-full border border-site-line bg-site-surface p-1 text-site-small"
    >
      <button
        type="button"
        role="radio"
        aria-checked={period === "month"}
        onClick={() => onChange("month")}
        className={cn(
          "cursor-pointer rounded-full px-3.5 py-1.5 transition-colors",
          focusRing,
          period === "month" ? "bg-site-inverse text-site-inverse-ink" : "text-site-muted hover:text-site-ink",
        )}
      >
        {t.billing.monthly}
      </button>
      <button
        type="button"
        role="radio"
        aria-checked={period === "year"}
        onClick={() => onChange("year")}
        className={cn(
          "inline-flex cursor-pointer items-center gap-1.5 rounded-full py-1.5 pr-2 pl-3.5 transition-colors",
          focusRing,
          period === "year" ? "bg-site-inverse text-site-inverse-ink" : "text-site-muted hover:text-site-ink",
        )}
      >
        <span>{t.billing.yearly}</span>
        <span
          className={cn(
            "rounded-full px-2 py-0.5 text-[0.6875rem] leading-4 transition-colors",
            period === "year" ? "bg-white/15 text-site-inverse-ink" : "bg-site-sunken text-site-ink-secondary",
          )}
        >
          {t.billing.save}
        </span>
      </button>
    </div>
  );
}

function TeamSizeSelector({
  t,
  teamSize,
  onChange,
}: {
  t: PricingDict;
  teamSize: number;
  onChange: (next: number) => void;
}) {
  // What the visitor is typing, kept until blur so the field can be cleared
  // and retyped; prices follow every valid number as it is typed.
  const [draft, setDraft] = useState<string | null>(null);
  return (
    <div
      role="group"
      aria-label={t.teamSize.label}
      className="inline-flex flex-wrap items-center justify-center gap-2 rounded-site-card border border-site-line bg-site-surface px-3 py-1.5 sm:rounded-full text-site-small"
    >
      <span className="inline-flex items-center gap-1.5 pl-1 text-site-muted">
        <Users className="size-3.5 shrink-0 text-site-ink" aria-hidden />
        <span>{t.teamSize.label}</span>
      </span>

      <div className="inline-flex items-center gap-1">
        {TEAM_SIZE_PRESETS.map((preset) => {
          const active = teamSize === preset;
          return (
            <button
              key={preset}
              type="button"
              aria-pressed={active}
              onClick={() => onChange(preset)}
              className={cn(
                "cursor-pointer rounded-full px-2.5 py-1 text-site-small tabular-nums transition-colors",
                focusRing,
                active
                  ? "bg-site-inverse text-site-inverse-ink"
                  : "text-site-muted hover:bg-site-sunken hover:text-site-ink",
              )}
            >
              {preset}
            </button>
          );
        })}
      </div>

      <div className="inline-flex items-center gap-1 sm:border-l sm:border-site-line sm:pl-2">
        <button
          type="button"
          aria-label={t.teamSize.decrease}
          disabled={teamSize <= MIN_TEAM_SIZE}
          onClick={() => onChange(clampTeamSize(teamSize - 1))}
          className={cn(
            "inline-flex size-6 cursor-pointer items-center justify-center rounded-full text-site-muted transition-colors hover:bg-site-sunken hover:text-site-ink disabled:cursor-not-allowed disabled:opacity-40",
            focusRing,
          )}
        >
          <Minus className="size-3.5" aria-hidden />
        </button>
        <input
          type="number"
          inputMode="numeric"
          min={MIN_TEAM_SIZE}
          max={MAX_TEAM_SIZE}
          aria-label={t.teamSize.inputLabel}
          value={draft ?? teamSize}
          onChange={(event) => {
            const raw = event.currentTarget.value;
            setDraft(raw);
            const parsed = Number.parseInt(raw, 10);
            if (!Number.isNaN(parsed)) onChange(clampTeamSize(parsed));
          }}
          onBlur={() => setDraft(null)}
          className={cn(
            "w-12 rounded-md border border-site-line bg-site-canvas px-1.5 py-0.5 text-center text-site-small text-site-ink tabular-nums [appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none [&::-webkit-outer-spin-button]:appearance-none",
            focusRing,
          )}
        />
        <button
          type="button"
          aria-label={t.teamSize.increase}
          disabled={teamSize >= MAX_TEAM_SIZE}
          onClick={() => onChange(clampTeamSize(teamSize + 1))}
          className={cn(
            "inline-flex size-6 cursor-pointer items-center justify-center rounded-full text-site-muted transition-colors hover:bg-site-sunken hover:text-site-ink disabled:cursor-not-allowed disabled:opacity-40",
            focusRing,
          )}
        >
          <Plus className="size-3.5" aria-hidden />
        </button>
        <span className="pr-1 text-site-small text-site-muted">{t.teamSize.membersUnit}</span>
      </div>
    </div>
  );
}

function PlanCard({
  id,
  t,
  period,
  teamSize,
  featured,
}: {
  id: CardPricingPlanId;
  t: PricingDict;
  period: BillingPeriod;
  teamSize: number;
  featured: boolean;
}) {
  const plan = t.plans[id];

  let price: string;
  let cadence: string;
  let note: string;
  let offer: string;

  if (id === "free") {
    price = usd(0);
    cadence = plan.cadence;
    note = teamSize > 2 ? t.teamSize.overFreeLimit : "";
    offer = "";
  } else if (id === "scale") {
    const flat = FLAT_PRICES.scale;
    price = usd(flat[period]);
    cadence = plan.cadence;
    note =
      period === "year"
        ? fill(t.yearlyNote, { price: usd(flat.month) })
        : fill(t.monthlyNote, { price: usd(flat.year) });
    offer = period === "year" ? fill(t.firstYear, { price: usd(flat.year * FIRST_YEAR_RATE) }) : "";
  } else {
    const seat = SEAT_PRICES[id];
    const unit = seat[period];
    const total = unit * teamSize;
    const altTotal = seat[period === "year" ? "month" : "year"] * teamSize;
    const periodNote =
      period === "year"
        ? fill(t.yearlyNote, { price: usd(altTotal) })
        : fill(t.monthlyNote, { price: usd(altTotal) });
    price = usd(total);
    cadence = teamSize === 1 ? plan.cadence : fill(t.teamSize.totalCadence, { count: String(teamSize) });
    note =
      teamSize === 1
        ? periodNote
        : fill(t.teamSize.unitBreakdown, { unit: usd(unit), note: periodNote });
    offer =
      period === "year"
        ? fill(t.firstYear, { price: usd(seat.year * teamSize * FIRST_YEAR_RATE) })
        : "";
  }

  return (
    <div
      data-plan={id}
      data-featured={featured ? "true" : undefined}
      className={cn(
        "flex flex-col rounded-site-card border bg-site-surface p-5 lg:p-6 xl:row-span-5 xl:grid xl:grid-rows-subgrid",
        featured ? "border-site-ink shadow-site-float" : "border-site-line",
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <h2 className="text-site-card text-site-ink">{plan.name}</h2>
        {featured ? (
          <span className="shrink-0 rounded-full bg-site-inverse px-2 py-0.5 text-[0.6875rem] leading-4 text-site-inverse-ink">
            {t.recommended}
          </span>
        ) : null}
      </div>
      <p className="mt-2 text-site-small text-site-muted text-pretty">{plan.audience}</p>
      <div className="mt-5">
        <div className="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5">
          <span className="font-site-display text-site-title leading-none text-site-ink tabular-nums">{price}</span>
          <span className="text-[0.8125rem] leading-snug text-site-muted">{cadence}</span>
        </div>
        <p className="mt-1.5 min-h-5 text-[0.8125rem] leading-5 text-site-faint">{note}</p>
        <p className="mt-0.5 min-h-5 text-[0.8125rem] leading-5 text-site-ink">
          {offer ? (
            <>
              <span className="mr-1.5 inline-block size-1.5 -translate-y-px rounded-full bg-site-ink align-middle" />
              {offer}
            </>
          ) : null}
        </p>
      </div>
      <div className="mt-5">
        <ActionLink href={CTA_HREF[id]} tone={featured ? "primary" : "secondary"} size="lg" className="w-full">
          {plan.cta}
        </ActionLink>
        <p className="mt-2.5 min-h-5 text-center text-site-small text-site-muted">
          {plan.ctaNote}
          {plan.ctaNoteLink ? (
            <>
              {" "}
              <SiteTextLink href="/contact-sales" className="text-site-ink underline underline-offset-2">
                {plan.ctaNoteLink}
              </SiteTextLink>
            </>
          ) : null}
        </p>
      </div>
      <div className="mt-6 border-t border-site-line pt-5">
        <p className="text-site-small text-site-ink">{plan.includes}</p>
        <ul className="mt-3 flex flex-col gap-2.5">
          {plan.features.map((feature) => (
            <li key={feature.label} className="flex items-start gap-2.5 text-site-small text-site-ink-secondary">
              <Check className="mt-0.5 size-4 shrink-0 text-site-ink" aria-hidden />
              <span>{feature.label}</span>
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}

function CellValue({ value, t }: { value: PricingCell; t: PricingDict }) {
  if (value === true) return <Check className="mx-auto size-4 text-site-ink" aria-label={t.included} />;
  if (value === false) return <Minus className="mx-auto size-4 text-site-faint" aria-label={t.notIncluded} />;
  return <span className="text-site-small text-site-ink-secondary">{value}</span>;
}

function ComparisonTable({ t }: { t: PricingDict }) {
  return (
    <div className="mt-site-block overflow-x-auto">
      <table className="w-full min-w-[54rem] border-collapse text-left">
        <thead>
          <tr className="border-b border-site-line">
            <th className="w-[25%] py-4 font-normal" />
            {TABLE_PLAN_IDS.map((id) => (
              <th key={id} scope="col" className="w-[15%] py-4 text-center text-site-body font-normal text-site-ink">
                {id === "enterprise" ? t.enterprise.name : t.plans[id].name}
              </th>
            ))}
          </tr>
        </thead>
        {t.compare.groups.map((group) => (
          <tbody key={group.title}>
            <tr>
              <th
                scope="colgroup"
                colSpan={6}
                className="pt-8 pb-3 font-site-mono text-site-label font-normal text-site-muted uppercase"
              >
                {group.title}
              </th>
            </tr>
            {group.rows.map((row) => (
              <tr key={row.label} className="border-b border-site-rule">
                <th scope="row" className="py-3 text-site-small font-normal text-site-ink">
                  {row.label}
                  {row.hint ? <span className="block text-site-small text-site-faint">{row.hint}</span> : null}
                </th>
                {row.cells.map((cell, index) => (
                  <td key={TABLE_PLAN_IDS[index]} className="py-3 text-center">
                    <CellValue value={cell} t={t} />
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        ))}
      </table>
    </div>
  );
}

export function PricingPage() {
  const { t: dict, locale } = useLocale();
  const t = dict.pricing;
  const [period, setPeriod] = useState<BillingPeriod>("year");
  const [teamSize, setTeamSize] = useState<number>(1);
  const trackedRef = useRef(false);
  useEffect(() => {
    if (trackedRef.current) return;
    trackedRef.current = true;
    captureEvent("pricing_viewed", {
      surface: "pricing_page",
      locale,
      trigger_source: "pricing_page",
    });
  }, [locale]);
  const offerEnds = new Intl.DateTimeFormat(locale, { dateStyle: "long", timeZone: "UTC" }).format(
    new Date(`${LAUNCH_OFFER_ENDS}T00:00:00Z`),
  );
  const featured = featuredPlanFor(period, teamSize);

  return (
    <SitePage>
      {/* Korean wraps between words; Chinese and Japanese must keep breaking between characters. */}
      <div className={cn(locale === "ko" && "break-keep")}>
        <Container className="flex flex-col items-center pt-10 pb-8 text-center lg:pt-12 lg:pb-10">
          <Eyebrow>{t.eyebrow}</Eyebrow>
          <h1 className="mt-2.5 max-w-[22ch] font-site-display text-site-heading text-site-ink text-balance">{t.title}</h1>
          <div className="mt-6 flex flex-col items-center gap-3">
            <LaunchOffer t={t} date={offerEnds} />
            <div className="flex flex-wrap items-center justify-center gap-3">
              <BillingToggle t={t} period={period} onChange={setPeriod} />
              <TeamSizeSelector t={t} teamSize={teamSize} onChange={setTeamSize} />
            </div>
            {featured === "scale" ? (
              <p className="text-site-small text-site-ink" data-slot="pricing-scale-hint">
                {fill(t.teamSize.scaleCheaperHint, { count: String(teamSize) })}
              </p>
            ) : null}
          </div>
        </Container>

        <Container className="pb-site-section">
          <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-4 xl:gap-y-0">
            {CARD_PLAN_IDS.map((id) => (
              <PlanCard
                key={id}
                id={id}
                t={t}
                period={period}
                teamSize={teamSize}
                featured={id === featured}
              />
            ))}
          </div>

          <div className="mt-4 flex flex-col justify-between gap-4 rounded-site-card border border-site-line bg-site-surface px-6 py-4 md:flex-row md:items-center">
            <div className="flex items-start gap-4">
              <Shield className="mt-0.5 size-5 shrink-0 text-site-ink" aria-hidden />
              <div>
                <div className="flex flex-wrap items-center gap-2">
                  <p className="text-site-body text-site-ink">{t.enterprise.title}</p>
                  <span className="rounded-full bg-site-sunken px-2 py-0.5 text-xs leading-4 text-site-ink-secondary">
                    {t.enterprise.badge}
                  </span>
                </div>
                <p className="mt-1 max-w-[44rem] text-site-small text-site-muted text-pretty">{t.enterprise.body}</p>
              </div>
            </div>
            <div className="flex shrink-0 md:pl-4">
              <ActionLink href="/contact-sales" tone="secondary">
                {t.enterprise.cta}
              </ActionLink>
            </div>
          </div>

          <div className="mt-4 flex flex-col justify-between gap-4 rounded-site-card border border-site-line bg-site-sunken p-6 md:flex-row md:items-center">
            <div className="flex items-start gap-4">
              <Server className="mt-0.5 size-5 shrink-0 text-site-ink" aria-hidden />
              <div>
                <p className="text-site-body text-site-ink">{t.selfHost.title}</p>
                <p className="mt-1.5 max-w-[42rem] text-site-small text-site-muted text-pretty">{t.selfHost.body}</p>
              </div>
            </div>
            <div className="flex shrink-0 gap-2 md:pl-4">
              <ActionLink href="/contact-sales" tone="secondary">
                {t.selfHost.contactSales}
              </ActionLink>
              <ActionLink href="/licensing" tone="ghost">
                {t.selfHost.licensing}
              </ActionLink>
            </div>
          </div>
        </Container>

        <Section>
          <Container>
            <SectionHeader title={t.compare.title} lead={t.compare.lead} />
            <ComparisonTable t={t} />
          </Container>
        </Section>

        <Section>
          <Container className="grid gap-site-block lg:grid-cols-[1fr_2fr]">
            <div className="flex items-start gap-3">
              <Bot className="mt-1.5 size-5 text-site-ink" aria-hidden />
              <h2 className="font-site-display text-site-heading text-site-ink">{t.faq.title}</h2>
            </div>
            <dl className="flex flex-col">
              {t.faq.items.map((item) => (
                <div key={item.question} className="border-b border-site-line py-5 first:pt-0">
                  <dt className="text-site-body text-site-ink">{item.question}</dt>
                  <dd className="mt-2 text-site-small text-site-muted text-pretty">
                    {fill(item.answer, { date: offerEnds })}
                  </dd>
                </div>
              ))}
            </dl>
          </Container>
        </Section>
      </div>
      <CtaBand />
    </SitePage>
  );
}
