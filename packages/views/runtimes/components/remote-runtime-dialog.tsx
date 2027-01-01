"use client";

import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from "@multica/ui/components/ui/dialog";
import type { ManagedCloudProvider } from "@multica/core/runtimes/managed-cloud";
import { useT } from "../../i18n";
import { AgentsApiConfiguration } from "./agents-api-configuration";
import { QoderConfiguration } from "./qoder-configuration";

/**
 * Connects the selected provider to the workspace. An existing connection is
 * managed on its runtime page instead.
 */
export function RemoteRuntimeDialog({
  onClose,
  onConnected,
  provider = "qoder_cloud",
}: {
  onClose: () => void;
  provider?: ManagedCloudProvider;
  /** Called after a first-time connection succeeds, before the dialog closes. */
  onConnected?: () => void;
}) {
  const { t } = useT("runtimes");
  const agentsApi = provider === "agents_api";
  const Configuration = agentsApi ? AgentsApiConfiguration : QoderConfiguration;
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent className="max-h-[85%] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{agentsApi ? t(($) => $.agents_api.connect_title) : t(($) => $.qoder.connect_title)}</DialogTitle>
          <DialogDescription>
            {agentsApi ? t(($) => $.agents_api.connect_description) : t(($) => $.qoder.connect_description)}
          </DialogDescription>
        </DialogHeader>
        <Configuration
          onConnected={() => {
            onConnected?.();
            onClose();
          }}
        />
      </DialogContent>
    </Dialog>
  );
}
