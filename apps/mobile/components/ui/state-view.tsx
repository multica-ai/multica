import { View } from "react-native";
import { Button } from "@/components/ui/button";
import { Text } from "@/components/ui/text";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

export function ErrorState({
  message,
  onRetry,
  retryLabel,
  className,
}: {
  message: string;
  onRetry: () => void;
  retryLabel: string;
  className?: string;
}) {
  return (
    <View
      className={cn(
        "mx-4 mt-4 gap-3 rounded-xl border border-border bg-card px-4 py-5",
        className,
      )}
    >
      <Text className="text-body-sm text-destructive">{message}</Text>
      <Button variant="outline" size="sm" onPress={onRetry} className="self-start">
        <Text>{retryLabel}</Text>
      </Button>
    </View>
  );
}

export function ListSkeleton({
  rows = 6,
  avatarSize = 38,
}: {
  rows?: number;
  avatarSize?: number;
}) {
  return (
    <View className="px-4 pt-4 gap-5">
      {Array.from({ length: rows }).map((_, i) => (
        <View key={i} className="flex-row gap-3">
          <Skeleton
            className="rounded-full"
            style={{ width: avatarSize, height: avatarSize }}
          />
          <View className="flex-1 gap-2 pt-1">
            <Skeleton className="h-3.5 w-3/4" />
            <Skeleton className="h-3 w-1/2" />
          </View>
        </View>
      ))}
    </View>
  );
}
