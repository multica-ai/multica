import { useState } from "react";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import {
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { copyText } from "@multica/ui/lib/clipboard";
import { useT } from "../../i18n";

export function RuntimeCommand({ value }: { value: string }) {
  const { t } = useT("runtimes");
  const [copied, setCopied] = useState<boolean>();
  return (
    <div>
      <div className="flex items-center gap-2 rounded-md bg-muted px-2.5 py-1.5">
        <code className="min-w-0 flex-1 select-all break-all text-caption">{value}</code>
        <Button
          variant="ghost"
          size="icon-xs"
          className="shrink-0"
          aria-label={t(($) => $.restart.copy, { command: value })}
          onClick={async () => setCopied(await copyText(value))}
        >
          <CopyCheckIcon copied={!!copied} className="size-3.5" />
        </Button>
      </div>
      {copied === false && (
        <p role="status" className="text-caption">
          {t(($) => $.restart.manual)}
        </p>
      )}
    </div>
  );
}

export function RestartGuide({
  name,
  profile,
  onClose,
}: {
  name: string;
  profile?: string;
  onClose: () => void;
}) {
  const { t } = useT("runtimes");
  const [kind, setKind] = useState(profile === undefined ? "" : profile ? "named" : "default");
  const [input, setInput] = useState(profile ?? "");
  const [commands, setCommands] = useState(false);
  const named = kind === "named";
  // Commands are pasted into a shell. Never interpolate arbitrary text, even
  // when a connected daemon provided the profile.
  const valid = kind === "default" || (named && /^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$/.test(input));
  const args = named ? " --profile " + input : "";
  return (
    <>
      <DialogHeader>
        <DialogTitle>{t(($) => $.restart.guide, { name })}</DialogTitle>
        <DialogDescription>{t(($) => $.restart.original)}</DialogDescription>
      </DialogHeader>
      <AnimatedHeight>
        {commands && valid ? (
          <div className="space-y-3 text-caption">
            <RuntimeCommand value={"multica daemon status" + args + " --output json"} />
            <p>{t(($) => $.restart.before, { profile: named ? input : '""' })}</p>
            <RuntimeCommand value={"multica daemon restart" + args} />
            <p>{t(($) => $.restart.after)}</p>
          </div>
        ) : (
          <div className="space-y-3">
            <div className="flex flex-wrap gap-2">
              <Button
                size="sm"
                variant={kind === "default" ? "secondary" : "outline"}
                aria-pressed={kind === "default"}
                onClick={() => setKind("default")}
              >
                {t(($) => $.restart.default)}
              </Button>
              <Button
                size="sm"
                variant={named ? "secondary" : "outline"}
                aria-pressed={named}
                onClick={() => setKind("named")}
              >
                {t(($) => $.restart.named)}
              </Button>
            </div>
            {named && (
              <>
                <Input
                  aria-label={t(($) => $.restart.named)}
                  placeholder={t(($) => $.restart.named)}
                  autoComplete="off"
                  value={input}
                  onChange={(e) => setInput(e.target.value)}
                />
                {input && !valid && (
                  <p className="text-caption text-destructive">{t(($) => $.restart.invalid)}</p>
                )}
              </>
            )}
          </div>
        )}
      </AnimatedHeight>
      <DialogFooter>
        {commands && (
          <Button size="sm" variant="outline" onClick={() => setCommands(false)}>
            {t(($) => $.restart.back)}
          </Button>
        )}
        <Button
          size="sm"
          disabled={!valid}
          onClick={() => (commands ? onClose() : setCommands(true))}
        >
          {commands ? t(($) => $.restart.close) : t(($) => $.restart.commands)}
        </Button>
      </DialogFooter>
    </>
  );
}
