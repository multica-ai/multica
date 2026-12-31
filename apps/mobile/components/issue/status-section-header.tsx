/**
 * Shared status group header for issue lists — used by My Issues, workspace
 * Issues, and Project Related Issues.
 *
 * Keeps the status icon and issue count protected (`shrink-0`) on a single
 * line while letting long custom status names truncate cleanly instead of
 * wrapping awkwardly or pushing the count off-screen.
 */
import { View } from "react-native";
import type { IssueStatus } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { StatusIcon } from "@/components/ui/status-icon";
import { TABULAR_NUMS } from "@/lib/typography";
import { useIssueStatuses } from "@/lib/use-issue-statuses";

interface Props {
  status: IssueStatus;
  count: number;
}

export function StatusSectionHeader({ status, count }: Props) {
  const catalog = useIssueStatuses();
  return (
    <View className="flex-row items-center gap-2 px-4 py-2 bg-background">
      <StatusIcon
        status={status}
        category={catalog.categoryOf(status)}
        icon={catalog.iconOf(status)}
        color={catalog.colorOf(status)}
        size={14}
      />
      <Text
        className="text-xs uppercase tracking-wider text-muted-foreground font-medium shrink"
        numberOfLines={1}
      >
        {catalog.labelOf(status)}
      </Text>
      <Text
        className="text-xs text-muted-foreground/60 shrink-0"
        numberOfLines={1}
        style={TABULAR_NUMS}
      >
        {count}
      </Text>
    </View>
  );
}
