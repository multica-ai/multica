/**
 * Projects browse page. Flat FlatList over the workspace's projects.
 *
 * Title and `+` button live in the native iOS Stack header (declared via
 * Stack.Screen options in parent `_layout.tsx`, overridden here to add
 * `headerRight`). Rendering an in-body title row on top of the native bar
 * would stack two "Projects" labels vertically.
 *
 * Sort: client-side by `updated_at` desc — most recently touched at top.
 * Mirrors web's default list ordering. WS `project:*` events keep the cache
 * fresh via the listing-level realtime hook (`useProjectsRealtime` in
 * `_layout.tsx`), so pull-to-refresh is rarely needed but kept for the
 * cellular-edge case where a WS reconnect missed events.
 */
import { useCallback, useMemo } from "react";
import {
  FlatList,
  RefreshControl,
  View,
} from "react-native";
import { SafeAreaView } from "react-native-safe-area-context";
import { useQuery } from "@tanstack/react-query";
import { Stack, router } from "expo-router";
import { EmptyState } from "@/components/ui/empty-state";
import { ErrorState, ListSkeleton } from "@/components/ui/state-view";
import { IconButton } from "@/components/ui/icon-button";
import { ProjectRow } from "@/components/project/project-row";
import { projectListOptions } from "@/data/queries/projects";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useT } from "@/lib/i18n";

export default function ProjectsPage() {
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const wsSlug = useWorkspaceStore((s) => s.currentWorkspaceSlug);
  const { t } = useT("projects");

  const { data, isLoading, error, refetch, isRefetching } = useQuery(
    projectListOptions(wsId),
  );

  const sorted = useMemo(() => {
    if (!data) return [];
    return data.filter((p) => !p.archived_at).sort(
      (a, b) =>
        new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime(),
    );
  }, [data]);

  const goCreate = useCallback(() => {
    if (wsSlug) router.push(`/${wsSlug}/project/new`);
  }, [wsSlug]);

  const headerRight = useCallback(() => {
    return <PlusButton onPress={goCreate} />;
  }, [goCreate]);

  return (
    <SafeAreaView className="flex-1 bg-background" edges={[]}>
      <Stack.Screen options={{ headerRight }} />

      {isLoading ? (
        <ListSkeleton rows={5} avatarSize={36} />
      ) : error ? (
        <ErrorState
          message={t("errors.load_failed", {
            message: error instanceof Error ? error.message : "unknown",
          })}
          onRetry={() => refetch()}
          retryLabel={t("common:actions.retry")}
        />
      ) : sorted.length === 0 ? (
        <ProjectsEmpty onCreate={goCreate} />
      ) : (
        <FlatList
          data={sorted}
          keyExtractor={(item) => item.id}
          ItemSeparatorComponent={() => (
            <View className="ml-[64px] h-px bg-border/80" />
          )}
          renderItem={({ item }) => (
            <ProjectRow
              project={item}
              onPress={() => {
                if (wsSlug) router.push(`/${wsSlug}/project/${item.id}`);
              }}
            />
          )}
          refreshControl={
            <RefreshControl refreshing={isRefetching} onRefresh={refetch} />
          }
          contentContainerClassName="pb-6"
        />
      )}
    </SafeAreaView>
  );
}

function PlusButton({ onPress }: { onPress: () => void }) {
  const { t } = useT("projects");
  return (
    <IconButton
      name="add"
      onPress={onPress}
      accessibilityLabel={t("navigation:routes.new_project")}
    />
  );
}

function ProjectsEmpty({ onCreate }: { onCreate: () => void }) {
  const { t } = useT("projects");
  return (
    <EmptyState
      icon="albums-outline"
      title={t("list.empty")}
      actionLabel={t("common:actions.create")}
      onAction={onCreate}
    />
  );
}
