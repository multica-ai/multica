"use client";

import { formatStorageBytes } from "@multica/core/billing";
import { useWorkspacePaths } from "@multica/core/paths";
import type { InboxItem } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";

/** Details values are strings; anything but a byte count is unknown. */
function parseBytes(value: string | undefined): number | null {
  const bytes = value ? Number(value) : Number.NaN;
  return Number.isFinite(bytes) && bytes >= 0 ? bytes : null;
}

/**
 * An upload was refused at the attachment storage limit (MUL-12471). Only
 * owners and admins receive it, so it leads to Billing, which holds the trial,
 * the upgrades and the cleanup of stored files.
 */
export function StorageQuotaNotice({ item }: { item: InboxItem }) {
  const { t, i18n } = useT("inbox");
  const navigation = useNavigation();
  const wsPaths = useWorkspacePaths();
  const used = parseBytes(item.details?.used_bytes);
  const limit = parseBytes(item.details?.limit_bytes);
  const body =
    used !== null && limit !== null
      ? t(($) => $.detail.storage_quota_exceeded_body, {
          used: formatStorageBytes(used, i18n.language),
          limit: formatStorageBytes(limit, i18n.language),
        })
      : item.body;

  return (
    <>
      {body ? (
        <div className="mt-4 whitespace-pre-wrap text-body leading-relaxed text-foreground">{body}</div>
      ) : null}
      <Button
        className="mt-4"
        size="sm"
        onClick={() => navigation.push(`${wsPaths.settings()}?tab=billing&from=storage_limit`)}
      >
        {t(($) => $.detail.storage_quota_action)}
      </Button>
    </>
  );
}
