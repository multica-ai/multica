import type { ComponentProps } from "react";
import { MessageCircle } from "@multica/ui/icons";
import { useT } from "../i18n";
import { IntegrationChannelIcon } from "../settings/components/integration-channel-icon";

const PLATFORM_ICONS = {
  feishu: "lark",
  slack: "slack",
  dingtalk: "dingtalk",
  telegram: "telegram",
  wecom: "wecom",
  weixin: "weixin",
} as const satisfies Record<string, ComponentProps<typeof IntegrationChannelIcon>["channel"]>;

type KnownPlatform = keyof typeof PLATFORM_ICONS;

function isKnownPlatform(channelType: string): channelType is KnownPlatform {
  return Object.hasOwn(PLATFORM_ICONS, channelType);
}

/** Names a stored platform key. One this client does not know keeps its key. */
export function useChatPlatformName() {
  const { t } = useT("common");
  return (channelType: string) =>
    isKnownPlatform(channelType) ? t(($) => $.channel_bind.platform[channelType]) : channelType;
}

export function ChatPlatformIcon({ channelType }: { channelType: string }) {
  if (isKnownPlatform(channelType)) {
    return <IntegrationChannelIcon channel={PLATFORM_ICONS[channelType]} />;
  }
  return (
    <span
      aria-hidden="true"
      className="flex size-5 shrink-0 items-center justify-center text-muted-foreground"
    >
      <MessageCircle className="size-4" />
    </span>
  );
}
