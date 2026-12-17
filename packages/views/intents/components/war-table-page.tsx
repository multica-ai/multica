"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useFeatureEnabled } from "@multica/core/config";
import { INTENTS_V1_FLAG } from "@multica/core/feature-flags";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import {
  buildIntentTree,
  cardHasIssues,
  intentWarTableOptions,
  summarizeWarTable,
  type IntentTreeNode,
} from "@multica/core/intents";
import type { IntentWarTable } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { AlertCircle, Target } from "@multica/ui/icons";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { CollectionCreateButton, CollectionPageHeader, CollectionPageState } from "../../layout/collection-page";
import { PAGE_GUTTER, PAGE_RAIL } from "../../layout/page-header";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { IntentCard } from "./intent-card";
import { IntentFormDialog } from "./intent-form-dialog";

const CARD_GRID = "grid grid-cols-1 gap-3 md:grid-cols-2 2xl:grid-cols-3";

function SummaryStrip({ board }: { board: IntentWarTable }) {
  const { t } = useT("intents");
  const summary = summarizeWarTable(board);
  const items = [
    { key: "waiting", label: t(($) => $.summary.waiting_on_you), value: summary.waitingOnYou },
    { key: "stuck", label: t(($) => $.summary.stuck), value: summary.stuckIntents },
    { key: "runs", label: t(($) => $.summary.live_runs), value: summary.liveRuns },
  ];
  return (
    <section aria-label={t(($) => $.summary.label)}>
      <dl className="grid grid-cols-3 gap-3">
        {items.map((item) => (
          <div key={item.key} className="flex min-w-0 flex-col gap-0.5 rounded-lg border bg-card px-3 py-2">
            <dt className="truncate text-caption text-muted-foreground">{item.label}</dt>
            <dd className="text-title font-semibold text-foreground">{item.value}</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

/**
 * One intent with the intents under it. A parent with children takes the
 * full row: its card, then its children's cards indented beneath it.
 */
function IntentGroup({ node }: { node: IntentTreeNode }) {
  const { t } = useT("intents");
  if (node.children.length === 0) return <IntentCard card={node.card} />;
  return (
    <div className="col-span-full flex flex-col gap-3">
      <IntentCard card={node.card} />
      <section
        aria-label={t(($) => $.card.sub_intents, { title: node.card.intent.title })}
        className={cn(CARD_GRID, "border-l-2 border-border pl-3 sm:pl-4")}
      >
        {node.children.map((child) => (
          <IntentGroup key={child.card.intent.id} node={child} />
        ))}
      </section>
    </div>
  );
}

function BoardSkeleton() {
  return (
    <div className={CARD_GRID} aria-hidden="true">
      {["a", "b", "c", "d"].map((key) => (
        <Skeleton key={key} className="h-48 rounded-lg" />
      ))}
    </div>
  );
}

/**
 * The war table: every intent at a glance, as a map rather than a list. It
 * refreshes live from issue, comment and run events (coalesced in
 * use-realtime-sync), so it needs no polling of its own.
 */
export function WarTablePage() {
  const { t } = useT("intents");
  const wsId = useCurrentWorkspace()?.id ?? "";
  const p = useWorkspacePaths();
  const { push } = useNavigation();
  const enabled = useFeatureEnabled(INTENTS_V1_FLAG, false);
  const [creating, setCreating] = useState(false);
  const { data: board, isPending, isError, refetch } = useQuery(intentWarTableOptions(wsId, enabled));
  const tree = useMemo(() => (board ? buildIntentTree(board.intents) : []), [board]);
  const showUnassigned = !!board && cardHasIssues(board.unassigned);

  const header = (
    <CollectionPageHeader
      icon={Target}
      title={t(($) => $.page.title)}
      actions={
        enabled ? (
          <CollectionCreateButton label={t(($) => $.page.create)} onClick={() => setCreating(true)} />
        ) : null
      }
    />
  );

  let body: React.ReactNode;
  if (!enabled) {
    body = <CollectionPageState icon={Target} title={t(($) => $.page.unavailable)} />;
  } else if (isPending) {
    body = <BoardSkeleton />;
  } else if (isError || !board) {
    body = (
      <CollectionPageState
        icon={AlertCircle}
        tone="destructive"
        role="alert"
        title={t(($) => $.page.error)}
        actions={
          <Button variant="outline" onClick={() => void refetch()}>
            {t(($) => $.page.retry)}
          </Button>
        }
      />
    );
  } else if (tree.length === 0 && !showUnassigned) {
    body = (
      <CollectionPageState
        icon={Target}
        title={t(($) => $.page.empty_title)}
        description={t(($) => $.page.empty_body)}
        actions={<Button onClick={() => setCreating(true)}>{t(($) => $.page.create)}</Button>}
      />
    );
  } else {
    body = (
      <>
        <SummaryStrip board={board} />
        <div className={CARD_GRID}>
          {tree.map((node) => (
            <IntentGroup key={node.card.intent.id} node={node} />
          ))}
          {showUnassigned && <IntentCard card={board.unassigned} className="border-dashed" />}
        </div>
      </>
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      {header}
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <div className={cn(PAGE_RAIL, PAGE_GUTTER, "flex flex-col gap-4 py-4")}>{body}</div>
      </div>
      <IntentFormDialog
        open={creating}
        onOpenChange={setCreating}
        onCreated={(intent) => push(p.intentDetail(intent.id))}
      />
    </div>
  );
}
