"use client";

import { createContext, use, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { ChevronDown, PenLine } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { EditorEscapeContext } from "./extensions/blur-shortcut";
import { useT } from "../i18n";

// One editor and one submit path, including mentions, uploads and failed
// sends. Never copy the draft into a second editor (updates are debounced).
export function useImageReply() {
  const home = useRef<HTMLDivElement>(null);
  const dismiss = useRef<(() => void) | null>(null);
  return useMemo(() => ({ home, dismiss }), []);
}

type Reply = ReturnType<typeof useImageReply>;

export const ImageReplyContext = createContext<(Reply & (
  | { issue: string; focus: () => void }
  | { agent: string }
)) | null>(null);

/** A stable portal target lets the editor travel without a React remount. */
export function ReplyComposer({ reply, children }: { reply: Reply | null; children: ReactNode }) {
  const [mount, setMount] = useState<HTMLDivElement | null>(null);
  if (!reply) return <>{children}</>;
  return (
    <div ref={reply.home} className="contents">
      <div ref={setMount} className="contents" />
      {mount && createPortal(<EditorEscapeContext value={reply.dismiss}>{children}</EditorEscapeContext>, mount)}
    </div>
  );
}

export function ImageReply({ onClose }: { onClose: () => void }) {
  const reply = use(ImageReplyContext);
  const { t } = useT("editor");
  const [writing, setWriting] = useState(false);
  const slot = useRef<HTMLDivElement>(null);
  const close = useRef(onClose);
  close.current = onClose;
  const home = reply?.home;
  const dismiss = reply?.dismiss;
  const focus = reply && "issue" in reply ? reply.focus : undefined;
  const focusRef = useRef(focus);
  focusRef.current = focus;

  useLayoutEffect(() => {
    const origin = home?.current;
    const mount = origin?.firstElementChild;
    const destination = slot.current;
    if (!writing || !origin || !mount || !destination || !dismiss) return;
    // Leave the same space in the conversation so its scroll anchor stays
    // put. The editor itself keeps its React parents and event handlers.
    const height = mount.firstElementChild?.getBoundingClientRect().height ?? 0;
    origin.style.cssText = `display:block;flex:none;height:${height}px`;
    destination.appendChild(mount);
    if (focusRef.current) focusRef.current();
    else mount.querySelector<HTMLElement>('[contenteditable="true"]')?.focus({ preventScroll: true });
    let current = true;
    dismiss.current = () => { if (current) close.current(); };
    return () => {
      current = false;
      dismiss.current = null;
      origin.appendChild(mount);
      origin.style.cssText = "";
    };
  }, [writing, home, dismiss]);

  if (!reply) return null;
  const target = "issue" in reply
    ? t(($) => $.attachment.comment_on, { name: reply.issue })
    : t(($) => $.attachment.message_to, { name: reply.agent });
  return (
    <div className="dark mx-auto w-full max-w-3xl shrink-0 px-4 pb-3 text-foreground">
      {writing ? (
        <>
          <div className="mx-auto flex max-w-2xl items-center justify-between gap-2 pb-1 text-label text-muted-foreground">
            <span className="truncate">{target}</span>
            <IconButton label={t(($) => $.attachment.hide_reply)} onClick={() => setWriting(false)}>
              <ChevronDown className="size-4" />
            </IconButton>
          </div>
          <div ref={slot} data-image-reply="" className="@container mx-auto max-h-[40vh] max-w-2xl overflow-y-auto p-1" />
        </>
      ) : (
        <div className="flex justify-center pt-1">
          <Button size="sm" variant="secondary" onClick={() => setWriting(true)}>
            <PenLine />{t(($) => $.attachment.write_reply)}
          </Button>
        </div>
      )}
    </div>
  );
}
