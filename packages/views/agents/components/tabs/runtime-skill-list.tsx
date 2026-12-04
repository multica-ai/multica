"use client";

import { useMemo, useRef, useState, type ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import type { RuntimeLocalSkillSummary } from "@multica/core/types";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Search, X } from "@multica/ui/icons";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { useT } from "../../../i18n";

interface SkillRow {
  skill: RuntimeLocalSkillSummary;
  disabled: boolean;
}

function ListSelect({
  label,
  value,
  items,
  onChange,
}: {
  label: string;
  value: string;
  items: { value: string; label: string }[];
  onChange: (value: string) => void;
}) {
  return (
    <Select
      value={value}
      items={items}
      onValueChange={(next) => {
        if (next !== null) onChange(next);
      }}
    >
      <SelectTrigger size="sm" aria-label={label} className="min-w-0 max-w-full">
        <SelectValue className="min-w-0 truncate" />
      </SelectTrigger>
      <SelectContent
        align="start"
        alignItemWithTrigger={false}
        className="w-max max-w-[min(24rem,var(--available-width))]"
      >
        {items.map((item) => (
          <SelectItem key={item.value} value={item.value}>
            <span className="wrap-anywhere whitespace-normal">{item.label}</span>
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

function pluginValue(name?: string) {
  return name ? `plugin:${name}` : "none";
}

export function RuntimeSkillList({
  rows,
  children,
}: {
  rows: SkillRow[];
  children: (row: SkillRow) => ReactNode;
}) {
  const { t, i18n } = useT("agents");
  const locale = i18n.resolvedLanguage ?? i18n.language;
  const [query, setQuery] = useState("");
  const [plugin, setPlugin] = useState("all");
  const [state, setState] = useState("all");
  const [sort, setSort] = useState("runtime");
  const searchRef = useRef<HTMLInputElement>(null);
  const reducedMotion = useReducedMotion();

  const pluginItems = useMemo(() => {
    const names = new Set(rows.flatMap(({ skill }) => (skill.plugin ? [skill.plugin] : [])));
    const namedPlugins = Array.from(names)
      .sort((a, b) => a.localeCompare(b, locale))
      .map((name) => ({ value: pluginValue(name), label: name }));
    return [
      { value: "all", label: t(($) => $.tab_body.skills.all_plugins) },
      { value: "none", label: t(($) => $.tab_body.skills.no_plugin) },
      ...namedPlugins,
    ];
  }, [rows, locale, t]);
  // A refresh can remove the plugin while this list stays mounted.
  if (!pluginItems.some((item) => item.value === plugin)) setPlugin("all");

  const term = query.trim().toLowerCase();
  const visible = rows.filter(
    ({ skill, disabled }) =>
      (plugin === "all" || plugin === pluginValue(skill.plugin)) &&
      (state === "all" || disabled === (state === "off")) &&
      (skill.name.toLowerCase().includes(term) || skill.plugin?.toLowerCase().includes(term)),
  );
  if (sort !== "runtime") {
    visible.sort(({ skill: a }, { skill: b }) => {
      if (sort === "plugin") {
        const byPlugin = (a.plugin ?? "").localeCompare(b.plugin ?? "", locale);
        if (byPlugin) return byPlugin;
      }
      return a.name.localeCompare(b.name, locale);
    });
  }

  const clearSearch = () => {
    setQuery("");
    searchRef.current?.focus();
  };
  const reset = () => {
    setPlugin("all");
    setState("all");
    setSort("runtime");
    clearSearch();
  };

  return (
    <div className="space-y-3">
      <div className="relative">
        <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
        <Input
          ref={searchRef}
          type="search"
          aria-label={t(($) => $.tab_body.skills.search_runtime)}
          placeholder={t(($) => $.tab_body.skills.search_runtime)}
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          className="pr-8 pl-8 [&::-webkit-search-cancel-button]:hidden"
        />
        {query && (
          <IconButton
            label={t(($) => $.tab_body.skills.clear_search)}
            onClick={clearSearch}
            className="absolute top-1/2 right-1 -translate-y-1/2"
            size="icon-xs"
          >
            <X />
          </IconButton>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <ListSelect
          label={t(($) => $.tab_body.skills.detail_plugin)}
          value={plugin}
          items={pluginItems}
          onChange={setPlugin}
        />
        <ListSelect
          label={t(($) => $.tab_body.skills.state_label)}
          value={state}
          onChange={setState}
          items={[
            { value: "all", label: t(($) => $.tab_body.skills.all_states) },
            { value: "on", label: t(($) => $.tab_body.skills.state_on) },
            { value: "off", label: t(($) => $.tab_body.skills.state_off) },
          ]}
        />
        <ListSelect
          label={t(($) => $.tab_body.skills.sort_label)}
          value={sort}
          onChange={setSort}
          items={[
            { value: "runtime", label: t(($) => $.tab_body.skills.sort_runtime) },
            { value: "name", label: t(($) => $.tab_body.skills.sort_name) },
            { value: "plugin", label: t(($) => $.tab_body.skills.sort_plugin) },
          ]}
        />
        {(query || plugin !== "all" || state !== "all" || sort !== "runtime") && (
          <Button size="xs" variant="ghost" onClick={reset}>
            {t(($) => $.tab_body.skills.reset)}
          </Button>
        )}
        <span
          role="status"
          className="ml-auto text-caption whitespace-nowrap text-muted-foreground tabular-nums"
        >
          {t(($) => $.tab_body.skills.results, { visible: visible.length, total: rows.length })}
        </span>
      </div>
      <AnimatePresence initial={false}>
        <motion.div
          key={JSON.stringify([plugin, state, sort])}
          initial={{ opacity: reducedMotion ? 1 : 0 }}
          animate={{ opacity: 1 }}
          transition={{
            duration: reducedMotion ? 0 : UI_MOTION_DURATION.fast,
            ease: UI_EASE_OUT,
          }}
        >
          {visible.length ? (
            <ul className="divide-y rounded-lg border bg-surface-raised/40">
              {visible.map(children)}
            </ul>
          ) : (
            <p className="rounded-lg border border-dashed px-4 py-6 text-caption text-muted-foreground">
              {t(($) => $.tab_body.skills.no_matches)}
            </p>
          )}
        </motion.div>
      </AnimatePresence>
    </div>
  );
}
