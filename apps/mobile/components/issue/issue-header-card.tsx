/**
 * Slim header for the issue detail screen.
 *
 * Linear iOS-inspired layout:
 *   - identifier (MUL-NN) above as a small muted label
 *   - title in a large bold treatment
 *   - attribute chip row below (status / priority / assignee / labels /
 *     project / due date) — tappable, opens picker sheets; read-only for a
 *     guest (MUL-9420), who also sees no agent activity
 *
 * The native iOS Stack header still renders `issue.identifier` as the
 * navigation title; the body re-renders it more prominently per the
 * reference screenshot.
 */
import { View } from "react-native";
import type { Issue } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { AttributeRow } from "./attribute-row";
import { AgentActivityRow } from "./agent-activity-row";
import { useIsGuest } from "@/lib/use-is-guest";

export function IssueHeaderCard({ issue }: { issue: Issue }) {
  const guest = useIsGuest();
  return (
    <View className="gap-3 px-4 pb-4 pt-5">
      <Text className="text-micro font-semibold uppercase tracking-[0.08em] text-tertiary">
        {issue.identifier}
      </Text>
      <Text className="text-headline font-semibold tracking-[-0.01em] text-foreground">
        {issue.title}
      </Text>
      {/* Activity row sits between title and attributes — it represents
       *  "who's doing this issue right now / who has done it" (dynamic),
       *  which is higher-IA than the static property chips below.
       *  Conditionally renders null when there are no tasks at all. */}
      {!guest && <AgentActivityRow issueId={issue.id} />}
      <AttributeRow issue={issue} readOnly={guest} />
    </View>
  );
}
