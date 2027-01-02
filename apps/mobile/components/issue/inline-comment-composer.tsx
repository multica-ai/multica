/**
 * Inline issue-comment composer — thin wrapper around the shared
 * `<MessageComposer>` with comment-specific wiring:
 *
 *   - `onSubmit` → `sendComment(useCreateComment(issueId), …)`
 *   - Reply target sourced from `useReplyTargetStore` (set by the
 *     comment long-press action sheet)
 *   - Mention picker path → `/[workspace]/mention-picker?mode=comment`
 *   - Upload context binds attachments to this issue
 *
 * All UI / state / chip plumbing lives in `MessageComposer`. The chat
 * composer (`components/chat/chat-composer.tsx`) uses the same component
 * with chat-mode props.
 */
import { useCallback, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { Attachment } from "@multica/core/types";
import {
  prepareComposerComment,
  sendComment,
  useCreateComment,
  type CreateCommentVars,
} from "@/data/mutations/issues";
import { useReplyTargetStore } from "@/data/stores/reply-target-store";
import { useWorkspaceStore } from "@/data/workspace-store";
import { MessageComposer } from "@/components/composer/message-composer";
import { useT } from "@/lib/i18n";

export function InlineCommentComposer({ issueId }: { issueId: string }) {
  const createComment = useCreateComment(issueId);
  const { t } = useT("issues");
  const qc = useQueryClient();
  const wsSlug = useWorkspaceStore((s) => s.currentWorkspaceSlug);
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const replyTarget = useReplyTargetStore((s) => s.target);
  const clearReplyTarget = useReplyTargetStore((s) => s.clear);
  // The send whose text MessageComposer restored after it failed. Only that
  // draft may reuse its key; any other send unlinks it.
  const restoredRef = useRef<CreateCommentVars | null>(null);

  const onSubmit = useCallback(
    async ({
      content,
      attachmentIds,
      attachments,
    }: {
      content: string;
      attachmentIds: string[];
      attachments?: Attachment[];
    }) => {
      const request = {
        content,
        parentId: replyTarget?.commentId,
        attachmentIds: attachmentIds.length > 0 ? attachmentIds : undefined,
        attachments,
      };
      // Sending the restored text unchanged keeps its key, so a comment the
      // server did save is not posted twice.
      const restored = restoredRef.current;
      restoredRef.current = null;
      const vars = prepareComposerComment(qc, wsId, issueId, restored, request);
      try {
        await sendComment(createComment, vars);
      } catch (err) {
        restoredRef.current = vars;
        // Rethrow so MessageComposer's catch path restores text + chips.
        // The optimistic timeline row stays with its inline
        // Failed · Retry · Discard affordance.
        throw err;
      }
    },
    [createComment, replyTarget, qc, wsId, issueId],
  );

  return (
    <MessageComposer
      onSubmit={onSubmit}
      mentionPickerPath={{
        pathname: "/[workspace]/mention-picker",
        params: { workspace: wsSlug ?? "", mode: "comment" },
      }}
      uploadContext={{ issueId }}
      placeholder={t("comments.composer_placeholder")}
      pillLabel={t("comments.composer_pill")}
      pillIcon="chatbubble-ellipses-outline"
      replyTarget={
        replyTarget
          ? {
              actorName: replyTarget.actorName,
              preview: replyTarget.preview,
            }
          : null
      }
      onClearReplyTarget={clearReplyTarget}
      expandTrigger={replyTarget?.commentId ?? null}
    />
  );
}
