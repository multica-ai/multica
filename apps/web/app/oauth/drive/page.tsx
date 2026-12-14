"use client";

import { useEffect, useRef, useState } from "react";
import { api } from "@multica/core/api";
import { sanitizeNextUrl, useAuthStore } from "@multica/core/auth";
import { useT } from "@multica/views/i18n";

export default function GoogleDriveCallback() {
  const { t } = useT("settings");
  const isLoading = useAuthStore((state) => state.isLoading);
  const user = useAuthStore((state) => state.user);
  const started = useRef(false);
  const [error, setError] = useState<string | null>(null);
  const [returnTo, setReturnTo] = useState("/");

  useEffect(() => {
    if (isLoading || started.current) return;
    started.current = true;
    const params = new URLSearchParams(window.location.search);
    const code = params.get("code");
    const state = params.get("state");
    window.history.replaceState(null, "", window.location.pathname);

    async function complete() {
      try {
        const stored = sessionStorage.getItem("multica.google-drive");
        sessionStorage.removeItem("multica.google-drive");
        const attempt: { state?: unknown; workspaceId?: unknown; returnTo?: unknown; sharing?: unknown } | null =
          stored ? JSON.parse(stored) : null;
        const destination = typeof attempt?.returnTo === "string" ? sanitizeNextUrl(attempt.returnTo) : null;
        if (destination) setReturnTo(destination);
        if (
          !user || !code || !state || !attempt || state !== attempt.state ||
          typeof attempt.workspaceId !== "string" || !destination
        ) {
          setError("");
          return;
        }
        const connection = await api.completeGoogleDriveConnection(attempt.workspaceId, state, code);
        if (connection.connected && connection.root_folder_id && (attempt.sharing === "members" || attempt.sharing === "link")) {
          const result = await api.applyGoogleDriveSharing(attempt.workspaceId, connection.root_folder_id, attempt.sharing).catch(() => null);
          try {
            sessionStorage.setItem(`multica.google-drive.sharing.${attempt.workspaceId}`, JSON.stringify({
              rootFolderId: connection.root_folder_id,
              mode: attempt.sharing,
              result,
            }));
          } catch {
            // Sharing has already been attempted. Return to the connection settings.
          }
        }
        window.location.replace(destination);
      } catch (cause) {
        setError(cause instanceof Error ? cause.message : "");
      }
    }
    void complete();
  }, [isLoading, user]);

  return (
    <main className="mx-auto flex min-h-dvh max-w-lg flex-col justify-center gap-3 px-6">
      <h1 className="text-title font-semibold">{t(($) => $.google_drive.title)}</h1>
      {error === null ? (
        <p role="status">{t(($) => $.vcs.connecting)}</p>
      ) : (
        <>
          <p role="alert">{error || t(($) => $.google_drive.error)}</p>
          <a href={returnTo} className="underline">{t(($) => $.google_drive.back)}</a>
        </>
      )}
    </main>
  );
}
