import { useId, useState, type FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from "@multica/ui/components/ui/tabs";
import { CheckCircle2 } from "@multica/ui/icons";
import { useT } from "@multica/views/i18n";
import {
  DEFAULT_RUNTIME_CONFIG,
  type RuntimeConfig,
} from "../../../shared/runtime-config";
import type {
  ServerSelection,
  ServerSelectResult,
  ServerTestResult,
} from "../../../shared/server-connection";
import { switchServer } from "../platform/switch-server";

type Failure =
  | Extract<ServerTestResult, { ok: false }>["reason"]
  | Extract<ServerSelectResult, { ok: false }>["reason"];

/** Shows which server Desktop connects to, and lets the person change it. */
export function ServerPicker({ endsSession = false }: { endsSession?: boolean }) {
  const { t } = useT("auth");
  const [open, setOpen] = useState(false);
  const { runtimeConfig } = window.desktopAPI;
  if (!runtimeConfig.ok) return null;

  const current = runtimeConfig.config;
  const name = isCloud(current)
    ? t(($) => $.desktop.server.cloud)
    : new URL(current.apiUrl).host;

  return (
    <>
      <p className="text-caption text-muted-foreground wrap-anywhere">
        {t(($) => $.desktop.server.current, { server: name })}{" "}
        <button
          type="button"
          className="text-primary underline-offset-4 hover:underline"
          onClick={() => setOpen(true)}
        >
          {t(($) => $.desktop.server.change)}
        </button>
      </p>
      {open && (
        <ServerDialog
          current={current}
          endsSession={endsSession}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
}

function ServerDialog({
  current,
  endsSession,
  onClose,
}: {
  current: RuntimeConfig;
  endsSession: boolean;
  onClose: () => void;
}) {
  const { t } = useT("auth");
  const queryClient = useQueryClient();
  const id = useId();
  const onCloud = isCloud(current);
  const [kind, setKind] = useState<ServerSelection["kind"]>(
    onCloud ? "cloud" : "custom",
  );
  const [address, setAddress] = useState(onCloud ? "" : current.apiUrl);
  const [tested, setTested] = useState<Extract<ServerTestResult, { ok: true }> | null>(null);
  const [webAddress, setWebAddress] = useState("");
  const [failure, setFailure] = useState<Failure | null>(null);
  const [busy, setBusy] = useState<"testing" | "switching" | null>(null);

  const confirmWebAddress = tested !== null && !tested.appUrlCertain;

  async function test() {
    setBusy("testing");
    setFailure(null);
    let result: ServerTestResult;
    try {
      result = await window.desktopAPI.testServer(address);
    } catch {
      result = { ok: false, reason: "unreachable" };
    }
    setBusy(null);
    if (!result.ok) {
      setTested(null);
      setFailure(result.reason);
      return null;
    }
    setTested(result);
    // A web address already on screen may have been corrected by hand.
    if (!confirmWebAddress) setWebAddress(result.appUrl);
    return result;
  }

  async function select(selection: ServerSelection) {
    setBusy("switching");
    setFailure(null);
    try {
      const result = await switchServer(selection, queryClient);
      // On success the window is reloading; stay busy until it does.
      if (result.ok) return;
      setFailure(result.reason);
    } catch {
      setFailure("save_failed");
    }
    setBusy(null);
  }

  async function handleSubmit(event: FormEvent) {
    event.preventDefault();
    if (busy) return;
    if (kind === "cloud") {
      await select({ kind });
      return;
    }
    const result = await test();
    if (!result) return;
    // The guessed web address has only just appeared: let it be read first.
    if (!result.appUrlCertain && !confirmWebAddress) return;
    await select({
      kind,
      apiUrl: result.apiUrl,
      appUrl: result.appUrlCertain ? result.appUrl : webAddress,
    });
  }

  return (
    <Dialog
      open
      onOpenChange={(next) => {
        if (!next && busy !== "switching") onClose();
      }}
    >
      <DialogContent showCloseButton={false}>
        <form onSubmit={handleSubmit} className="contents">
          <DialogHeader>
            <DialogTitle>{t(($) => $.desktop.server.title)}</DialogTitle>
            {endsSession && (
              <DialogDescription>
                {t(($) => $.desktop.server.ends_session)}
              </DialogDescription>
            )}
          </DialogHeader>
          <Tabs
            value={kind}
            onValueChange={(value) => {
              setKind(value === "cloud" ? "cloud" : "custom");
              setFailure(null);
            }}
            className="gap-4"
          >
            <TabsList className="w-full">
              <TabsTrigger value="cloud" disabled={busy !== null}>
                {t(($) => $.desktop.server.cloud)}
              </TabsTrigger>
              <TabsTrigger value="custom" disabled={busy !== null}>
                {t(($) => $.desktop.server.self_hosted)}
              </TabsTrigger>
            </TabsList>
            <TabsContent value="custom" className="space-y-4">
              <div className="space-y-2">
                <Label htmlFor={`${id}-address`}>
                  {t(($) => $.desktop.server.address)}
                </Label>
                <div className="flex gap-2">
                  <Input
                    id={`${id}-address`}
                    value={address}
                    placeholder={t(($) => $.desktop.server.address_placeholder)}
                    autoFocus
                    autoCapitalize="none"
                    autoCorrect="off"
                    spellCheck={false}
                    disabled={busy !== null}
                    onChange={(event) => {
                      setAddress(event.target.value);
                      setTested(null);
                      setFailure(null);
                    }}
                  />
                  <Button
                    type="button"
                    variant="outline"
                    disabled={!address.trim() || busy !== null}
                    onClick={() => void test()}
                  >
                    {busy === "testing"
                      ? t(($) => $.desktop.server.testing)
                      : t(($) => $.desktop.server.test)}
                  </Button>
                </div>
                {tested && (
                  <p
                    role="status"
                    className="flex items-center gap-1.5 text-caption text-success"
                  >
                    <CheckCircle2 aria-hidden="true" className="size-3.5 shrink-0" />
                    <span className="wrap-anywhere">
                      {t(($) => $.desktop.server.connected, {
                        address: tested.apiUrl,
                      })}
                    </span>
                  </p>
                )}
              </div>
              {confirmWebAddress && (
                <div className="space-y-2">
                  <Label htmlFor={`${id}-web`}>
                    {t(($) => $.desktop.server.web_address)}
                  </Label>
                  <Input
                    id={`${id}-web`}
                    value={webAddress}
                    autoCapitalize="none"
                    autoCorrect="off"
                    spellCheck={false}
                    disabled={busy !== null}
                    onChange={(event) => {
                      setWebAddress(event.target.value);
                      setFailure(null);
                    }}
                  />
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.desktop.server.web_address_hint)}
                  </p>
                </div>
              )}
            </TabsContent>
          </Tabs>
          {failure && (
            <p role="alert" className="text-body text-destructive">
              {t(($) => $.desktop.server.errors[failure])}
            </p>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={busy === "switching"}
              onClick={onClose}
            >
              {t(($) => $.desktop.server.cancel)}
            </Button>
            <Button
              type="submit"
              disabled={
                busy !== null ||
                (kind === "cloud" ? onCloud : !address.trim())
              }
            >
              {busy === "switching"
                ? t(($) => $.desktop.server.switching)
                : t(($) => $.desktop.server.use)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function isCloud(config: RuntimeConfig): boolean {
  return config.apiUrl === DEFAULT_RUNTIME_CONFIG.apiUrl;
}
