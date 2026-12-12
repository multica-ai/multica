"use client";

import { useEffect, useId, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import {
  telegramKeys,
  telegramMenuOptions,
  telegramMenuErrors,
} from "@multica/core/telegram";
import type {
  TelegramMenuConfig,
  TelegramMenuSettings,
} from "@multica/core/types";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@multica/ui/components/ui/dialog";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import {
  AlertDialog,
  AlertDialogPortal,
  AlertDialogOverlay,
  AlertDialogContent,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogCancel,
  AlertDialogAction,
} from "@multica/ui/components/ui/alert-dialog";
import { X } from "@multica/ui/icons";
import { copyText } from "@multica/ui/lib/clipboard";
import { useT } from "../../i18n";

type Props = {
  workspaceId: string;
  installationId: string;
  botUsername: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
};

export function TelegramMenuDialog(props: Props) {
  const { t } = useT("settings");
  const [busy, setBusy] = useState(false);
  const query = useQuery({
    ...telegramMenuOptions(props.workspaceId, props.installationId),
    enabled: props.open,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  return (
    <Dialog
      open={props.open}
      onOpenChange={(next) => {
        if (!busy) props.onOpenChange(next);
      }}
    >
      <DialogContent
        showCloseButton={!busy}
        className="flex max-h-[85%] flex-col sm:max-w-4xl"
      >
        <DialogHeader>
          <DialogTitle>{t(($) => $.telegram.menu.title)}</DialogTitle>
          <DialogDescription>
            {t(($) => $.telegram.menu.description)}
          </DialogDescription>
        </DialogHeader>
        {props.open && (query.isPending || query.isFetching) ? (
          <p role="status">{t(($) => $.telegram.menu.loading)}</p>
        ) : null}
        {query.isError ? (
          <div role="alert">
            {t(($) => $.telegram.menu.load_error)}{" "}
            <Button variant="outline" onClick={() => void query.refetch()}>
              {t(($) => $.telegram.menu.retry)}
            </Button>
          </div>
        ) : null}
        {props.open && query.data && !query.isFetching && !query.isError ? (
          <MenuEditor
            key={props.installationId}
            {...props}
            initial={query.data}
            onPendingChange={setBusy}
          />
        ) : null}
      </DialogContent>
    </Dialog>
  );
}

function MenuEditor({
  workspaceId,
  installationId,
  botUsername,
  onOpenChange,
  initial,
  onPendingChange,
}: Props & {
  initial: TelegramMenuSettings;
  onPendingChange: (pending: boolean) => void;
}) {
  const { t, i18n } = useT("settings");
  const queryClient = useQueryClient();
  const prefix = useId();
  const [draft, setDraft] = useState<TelegramMenuConfig>(() =>
    structuredClone(
      initial.menu ?? {
        audience: { mode: "selected", user_ids: [] },
        root_text: t(($) => $.telegram.menu.root_default),
        back_text: t(($) => $.telegram.menu.back_default),
        pages: [],
      },
    ),
  );
  const [settings, setSettings] = useState(initial);
  const [search, setSearch] = useState("");
  const [showSyncResults, setShowSyncResults] = useState(false);
  const [copyStatus, setCopyStatus] = useState("");
  const [errorPaths, setErrorPaths] = useState<Set<string>>(() => new Set());
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [removePageCount, setRemovePageCount] = useState(0);
  const errors = telegramMenuErrors(draft);
  const mutation = useMutation({
    mutationFn: (body: { menu?: TelegramMenuConfig | null }) =>
      api.updateTelegramMenu(workspaceId, installationId, body),
    onSuccess: (next) => {
      setConfirmRemove(false);
      setSettings(next);
      setShowSyncResults(true);
      setErrorPaths(new Set());
      setDraft((current) =>
        next.menu
          ? structuredClone(next.menu)
          : { ...current, pages: [] },
      );
      queryClient.setQueryData(
        telegramKeys.menu(workspaceId, installationId),
        next,
      );
      void queryClient.invalidateQueries({
        queryKey: telegramKeys.installations(workspaceId),
      });
      if (next.sync_results.every((result) => result.ok)) {
        onOpenChange(false);
        toast.success(
          next.menu
            ? t(($) => $.telegram.menu.saved)
            : t(($) => $.telegram.menu.removed),
        );
      }
    },
  });
  useEffect(() => {
    onPendingChange(mutation.isPending);
    return () => onPendingChange(false);
  }, [mutation.isPending, onPendingChange]);
  const change = (next: TelegramMenuConfig, structural = false) => {
    if (structural) setErrorPaths(new Set());
    setDraft(next);
    setShowSyncResults(false);
    mutation.reset();
  };
  const selected = draft.audience.user_ids ?? [];
  const bound = settings.members.filter((m) => m.bound_at);
  const failures = settings.sync_results.filter((r) => !r.ok);
  const mutationError =
    mutation.error instanceof Error
      ? mutation.error.message
      : t(($) => $.telegram.menu.save_error);
  const pageChange = (
    i: number,
    patch: Partial<TelegramMenuConfig["pages"][number]>,
    structural = false,
  ) =>
    change({
      ...draft,
      pages: draft.pages.map((p, index) =>
        index === i ? { ...p, ...patch } : p,
      ),
    }, structural);
  const hasError = (path: string) => errorPaths.has(path) && !!errors[path];
  const error = (path: string) => {
    const code = errors[path];
    return hasError(path) && code ? (
      <p
        id={`${prefix}-${path}-error`}
        className="text-caption text-destructive"
      >
        {code === "count"
          ? path === "pages"
            ? t(($) => $.telegram.menu.errors.pages_count)
            : t(($) => $.telegram.menu.errors.buttons_count)
          : t(($) => $.telegram.menu.errors[code])}
      </p>
    ) : null;
  };
  const field = (
    path: string,
    label: string,
    value: string,
    update: (value: string) => void,
    multiline = false,
  ) => (
    <div className="grid gap-1 text-caption" key={path}>
      <label htmlFor={`${prefix}-${path}`}>{label}</label>
      {multiline ? (
        <Textarea
          id={`${prefix}-${path}`}
          value={value}
          onChange={(e) => update(e.target.value)}
          aria-invalid={hasError(path)}
          aria-describedby={
            hasError(path) ? `${prefix}-${path}-error` : undefined
          }
        />
      ) : (
        <Input
          id={`${prefix}-${path}`}
          value={value}
          onChange={(e) => update(e.target.value)}
          aria-invalid={hasError(path)}
          aria-describedby={
            hasError(path) ? `${prefix}-${path}-error` : undefined
          }
        />
      )}{" "}
      {error(path)}
    </div>
  );
  const move = <T,>(items: T[], index: number, step: number) => {
    const next = [...items];
    [next[index], next[index + step]] = [next[index + step]!, next[index]!];
    return next;
  };
  const copyBot = async () =>
    setCopyStatus(
      (await copyText(`https://t.me/${encodeURIComponent(botUsername)}`))
        ? t(($) => $.telegram.menu.copied)
        : t(($) => $.telegram.menu.copy_error),
    );
  const memberName = (id: string) =>
    settings.members.find((m) => m.user_id === id)?.name ??
    t(($) => $.telegram.menu.unavailable_member);
  return (
    <>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <fieldset disabled={mutation.isPending} className="space-y-5 px-1">
          <section className="space-y-2">
            <h3 className="text-body font-medium">
              {t(($) => $.telegram.menu.audience)}
            </h3>
            <div className="flex flex-wrap gap-4">
              {(["selected", "all_bound"] as const).map((mode) => (
                <label
                  className="flex items-center gap-2 text-caption"
                  key={mode}
                >
                  <input
                    type="radio"
                    name={`${prefix}-audience`}
                    checked={draft.audience.mode === mode}
                    onChange={() =>
                      change({
                        ...draft,
                        audience:
                          mode === "all_bound"
                            ? { mode }
                            : { mode, user_ids: selected },
                      })
                    }
                  />
                  {t(($) => $.telegram.menu[mode])}
                </label>
              ))}
            </div>
            {draft.audience.mode === "selected" ? (
              <>
                <div className="flex flex-wrap gap-2">
                  {selected.map((id) => {
                    const member = settings.members.find(
                      (m) => m.user_id === id,
                    );
                    return (
                      <Button
                        key={id}
                        variant="outline"
                        size="xs"
                        className={
                          !member?.bound_at ? "text-warning" : undefined
                        }
                        onClick={() =>
                          change({
                            ...draft,
                            audience: {
                              mode: "selected",
                              user_ids: selected.filter((v) => v !== id),
                            },
                          })
                        }
                        aria-label={t(($) => $.telegram.menu.remove_member, {
                          name: memberName(id),
                        })}
                      >
                        {memberName(id)}
                        {!member?.bound_at
                          ? ` · ${t(($) => $.telegram.menu.unbound_selected)}`
                          : ""}
                        <X />
                      </Button>
                    );
                  })}
                </div>
                <Popover>
                  <PopoverTrigger
                    render={<Button size="sm" variant="outline" />}
                  >
                    {t(($) => $.telegram.menu.select_members)}
                  </PopoverTrigger>
                  <PopoverContent className="w-80 space-y-3" align="start">
                    <Input
                      aria-label={t(($) => $.telegram.menu.search)}
                      placeholder={t(($) => $.telegram.menu.search)}
                      value={search}
                      onChange={(e) => setSearch(e.target.value)}
                    />
                    <div className="max-h-64 space-y-3 overflow-y-auto">
                      {[true, false].map((isBound) => (
                        <section key={String(isBound)} className="space-y-2">
                          <h4 className="text-caption font-medium">
                            {isBound
                              ? t(($) => $.telegram.menu.bound_to, {
                                  bot: botUsername,
                                })
                              : t(($) => $.telegram.menu.unbound)}
                          </h4>
                          {settings.members
                            .filter(
                              (m) =>
                                !!m.bound_at === isBound &&
                                m.name
                                  .toLowerCase()
                                  .includes(search.toLowerCase()),
                            )
                            .map((m) => (
                              <label
                                className={`flex items-center gap-2 text-caption ${!isBound ? "text-muted-foreground" : ""}`}
                                key={m.user_id}
                              >
                                <Checkbox
                                  className="aria-disabled:cursor-not-allowed aria-disabled:opacity-40 aria-disabled:bg-muted"
                                  aria-label={m.name}
                                  checked={selected.includes(m.user_id)}
                                  disabled={!isBound || mutation.isPending}
                                  onCheckedChange={(checked) =>
                                    change({
                                      ...draft,
                                      audience: {
                                        mode: "selected",
                                        user_ids: checked
                                          ? [...selected, m.user_id]
                                          : selected.filter(
                                              (id) => id !== m.user_id,
                                            ),
                                      },
                                    })
                                  }
                                />
                                <span aria-hidden="true">
                                  {" "}
                                  <ActorAvatar
                                    name={m.name}
                                    initials={m.name.slice(0, 1)}
                                    avatarUrl={resolvePublicFileUrl(
                                      m.avatar_url,
                                    )}
                                    size="sm"
                                  />
                                </span>
                                <span>
                                  {m.name}
                                  {m.bound_at ? (
                                    <span className="block text-micro text-muted-foreground">
                                      {t(($) => $.telegram.menu.bound_date, {
                                        date: new Date(
                                          m.bound_at,
                                        ).toLocaleDateString(
                                          i18n.resolvedLanguage ??
                                            i18n.language,
                                        ),
                                      })}
                                    </span>
                                  ) : null}
                                </span>
                              </label>
                            ))}
                        </section>
                      ))}
                    </div>
                    <p className="text-caption text-muted-foreground">
                      {t(($) => $.telegram.menu.bind_hint, {
                        bot: botUsername,
                      })}
                    </p>
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => void copyBot()}
                    >
                      {t(($) => $.telegram.menu.copy_bot)}
                    </Button>
                  </PopoverContent>
                </Popover>
              </>
            ) : (
              <p className="text-caption text-muted-foreground">
                {bound.length
                  ? t(($) => $.telegram.menu.all_summary, {
                      count: bound.length,
                      names: bound.map((m) => m.name).join(", "),
                    })
                  : t(($) => $.telegram.menu.all_future)}
              </p>
            )}
            {!bound.length ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.telegram.menu.empty, { bot: botUsername })}{" "}
                <Button variant="link" size="xs" onClick={() => void copyBot()}>
                  {t(($) => $.telegram.menu.copy_bot)}
                </Button>
              </p>
            ) : null}
            {copyStatus ? (
              <p role="status" className="text-caption">
                {copyStatus}
              </p>
            ) : null}
          </section>
          <div className="grid gap-3 sm:grid-cols-2">
            {field(
              "root_text",
              t(($) => $.telegram.menu.root_text),
              draft.root_text,
              (value) => change({ ...draft, root_text: value }),
            )}
            {field(
              "back_text",
              t(($) => $.telegram.menu.back_text),
              draft.back_text,
              (value) => change({ ...draft, back_text: value }),
            )}
          </div>
          {draft.pages.map((page, i) => (
            <section className="space-y-3 rounded-lg border p-3" key={i}>
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="mr-auto text-body font-medium">
                  /{page.command || "..."}
                </h3>
                <Button
                  variant="ghost"
                  size="xs"
                  disabled={!i}
                  onClick={() =>
                    change({ ...draft, pages: move(draft.pages, i, -1) }, true)
                  }
                >
                  {t(($) => $.telegram.menu.up)}
                </Button>
                <Button
                  variant="ghost"
                  size="xs"
                  disabled={i === draft.pages.length - 1}
                  onClick={() =>
                    change({ ...draft, pages: move(draft.pages, i, 1) }, true)
                  }
                >
                  {t(($) => $.telegram.menu.down)}
                </Button>
                <Button
                  variant="ghost"
                  size="xs"
                  onClick={() =>
                    change({
                      ...draft,
                      pages: draft.pages.filter((_, index) => index !== i),
                    }, true)
                  }
                >
                  {t(($) => $.telegram.menu.remove_page)}
                </Button>
              </div>
              <div className="grid gap-3 sm:grid-cols-2">
                {field(
                  `pages.${i}.command`,
                  t(($) => $.telegram.menu.command, { index: i + 1 }),
                  page.command,
                  (value) => pageChange(i, { command: value }),
                )}
                {field(
                  `pages.${i}.title`,
                  t(($) => $.telegram.menu.page_title, { index: i + 1 }),
                  page.title,
                  (value) => pageChange(i, { title: value }),
                )}
              </div>
              {page.actions.map((action, j) => (
                <div className="space-y-2 rounded-md bg-muted/30 p-3" key={j}>
                  <div className="grid gap-3 sm:grid-cols-2">
                    {field(
                      `pages.${i}.actions.${j}.id`,
                      t(($) => $.telegram.menu.action_id, { index: j + 1 }),
                      action.id,
                      (value) =>
                        pageChange(i, {
                          actions: page.actions.map((a, k) =>
                            k === j ? { ...a, id: value } : a,
                          ),
                        }),
                    )}
                    {field(
                      `pages.${i}.actions.${j}.label`,
                      t(($) => $.telegram.menu.action_label, { index: j + 1 }),
                      action.label,
                      (value) =>
                        pageChange(i, {
                          actions: page.actions.map((a, k) =>
                            k === j ? { ...a, label: value } : a,
                          ),
                        }),
                    )}
                  </div>
                  {field(
                    `pages.${i}.actions.${j}.request`,
                    t(($) => $.telegram.menu.request, { index: j + 1 }),
                    action.request,
                    (value) =>
                      pageChange(i, {
                        actions: page.actions.map((a, k) =>
                          k === j ? { ...a, request: value } : a,
                        ),
                      }),
                    true,
                  )}
                  <div className="flex flex-wrap gap-2">
                    <Button
                      variant="ghost"
                      size="xs"
                      disabled={!j}
                      onClick={() =>
                        pageChange(i, { actions: move(page.actions, j, -1) }, true)
                      }
                    >
                      {t(($) => $.telegram.menu.up)}
                    </Button>
                    <Button
                      variant="ghost"
                      size="xs"
                      disabled={j === page.actions.length - 1}
                      onClick={() =>
                        pageChange(i, { actions: move(page.actions, j, 1) }, true)
                      }
                    >
                      {t(($) => $.telegram.menu.down)}
                    </Button>
                    <Button
                      variant="ghost"
                      size="xs"
                      onClick={() =>
                        pageChange(i, {
                          actions: page.actions.filter((_, k) => k !== j),
                        }, true)
                      }
                    >
                      {t(($) => $.telegram.menu.remove_button)}
                    </Button>
                  </div>
                </div>
              ))}
              {error(`pages.${i}.actions`)}
              <Button
                variant="outline"
                size="sm"
                disabled={page.actions.length >= 32}
                onClick={() =>
                  pageChange(i, {
                    actions: [
                      ...page.actions,
                      { id: "", label: "", request: "" },
                    ],
                  }, true)
                }
              >
                {t(($) => $.telegram.menu.add_button)}
              </Button>
            </section>
          ))}
          {error("pages")}
          <Button
            variant="outline"
            size="sm"
            disabled={draft.pages.length >= 32}
            onClick={() =>
              change({
                ...draft,
                pages: [
                  ...draft.pages,
                  {
                    command: "",
                    title: "",
                    actions: [{ id: "", label: "", request: "" }],
                  },
                ],
              }, true)
            }
          >
            {t(($) => $.telegram.menu.add_page)}
          </Button>
        </fieldset>
      </div>
      {mutation.isError && !confirmRemove ? (
        <p role="alert" className="text-caption text-destructive">
          {mutationError}
        </p>
      ) : null}
      {showSyncResults && failures.length ? (
        <div role="status" className="space-y-1 text-caption">
          {failures.map((result) => (
            <p className="text-warning" key={result.user_id}>
              {memberName(result.user_id)}: {result.error}
              {result.retry_after
                ? t(($) => $.telegram.menu.retry_after, {
                    seconds: result.retry_after,
                  })
                : null}
            </p>
          ))}
          {failures.length ? (
            <Button
              disabled={mutation.isPending}
              variant="outline"
              size="sm"
              onClick={() => mutation.mutate({})}
            >
              {t(($) => $.telegram.menu.retry_sync)}
            </Button>
          ) : null}
        </div>
      ) : null}
      <DialogFooter className="shrink-0 flex-wrap">
        <Button
          variant="destructive"
          disabled={mutation.isPending || !settings.menu}
          onClick={() => {
            mutation.reset();
            setRemovePageCount(settings.menu?.pages.length ?? 0);
            setConfirmRemove(true);
          }}
        >
          {t(($) => $.telegram.menu.remove_menu)}
        </Button>
        <Button
          variant="outline"
          disabled={mutation.isPending}
          onClick={() => onOpenChange(false)}
        >
          {t(($) => $.telegram.menu.cancel)}
        </Button>
        <Button
          disabled={mutation.isPending}
          aria-busy={mutation.isPending}
          onClick={() => {
            setErrorPaths(new Set(Object.keys(errors)));
            if (!Object.keys(errors).length) mutation.mutate({ menu: draft });
          }}
        >
          {t(($) => $.telegram.menu.save)}
        </Button>
      </DialogFooter>
      <AlertDialog
        open={confirmRemove}
        onOpenChange={(next) => {
          if (mutation.isPending) return;
          setConfirmRemove(next);
          if (!next) mutation.reset();
        }}
      >
        {/* Nested alert dialogs need an explicit backdrop to dim the editor. */}
        <AlertDialogPortal>
          <AlertDialogOverlay forceRender />
        </AlertDialogPortal>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.telegram.menu.remove_confirm_title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.telegram.menu.remove_confirm_description, {
                count: removePageCount,
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {mutation.isError ? (
            <p role="alert" className="text-caption text-destructive">
              {mutationError}
            </p>
          ) : null}
          <AlertDialogFooter>
            <AlertDialogCancel disabled={mutation.isPending}>
              {t(($) => $.telegram.menu.cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={mutation.isPending}
              aria-busy={mutation.isPending}
              onClick={() => mutation.mutate({ menu: null })}
            >
              {t(($) => $.telegram.menu.remove_confirm_action)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
