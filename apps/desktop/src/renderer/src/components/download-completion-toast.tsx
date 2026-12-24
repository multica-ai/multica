import { useEffect } from "react";
import { toast } from "sonner";
import { useT } from "@multica/views/i18n";

export function DownloadCompletionToast() {
  const { t } = useT("editor");

  useEffect(() => {
    return window.desktopAPI.onDownloadComplete?.(({ id, filename }) => {
      toast(t(($) => $.attachment.download_ready, { filename }), {
        duration: 15_000,
        action: {
          label: t(($) => $.attachment.show_in_folder),
          onClick: () => {
            void window.desktopAPI.revealDownload(id);
          },
        },
      });
    });
  }, [t]);

  return null;
}
