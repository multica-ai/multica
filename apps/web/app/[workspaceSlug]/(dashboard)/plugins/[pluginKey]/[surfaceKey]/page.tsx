"use client";

import { use } from "react";
import { PluginPageRoute } from "@multica/views/plugins";

export default function PluginPage({
  params,
}: {
  params: Promise<{ pluginKey: string; surfaceKey: string }>;
}) {
  const { pluginKey, surfaceKey } = use(params);
  return <PluginPageRoute pluginKey={pluginKey} surfaceKey={surfaceKey} />;
}
