"use client";

import { useId, type ReactNode } from "react";
import { Loader2, RefreshCw } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@multica/ui/components/ui/select";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

export function EditConnectionDialog({
  emptyCatalogLabel, busy, onClose, name, setName, credentialFields, extraFields, environmentId, setEnvironmentId,
  items = [], loading, succeeded, catalogError, canLoad, load, error, canSubmit, submit,
}: {
  emptyCatalogLabel?: string; busy: boolean; onClose: () => void;
  name: string; setName: (name: string) => void; credentialFields: ReactNode; extraFields?: ReactNode;
  environmentId?: string; setEnvironmentId?: (id: string) => void;
  items?: { id: string; name: string }[]; loading?: boolean; succeeded?: boolean; catalogError?: Error | null;
  canLoad?: boolean; load?: () => void; error: Error | null; canSubmit: boolean; submit: () => Promise<void>;
}) {
  const { t } = useT("runtimes");
  const id = useId();
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t(($) => $.managed_connection.page.edit_connection_title)}</DialogTitle>
          <DialogDescription>
            {t(($) => $.managed_connection.page.edit_connection_hint)}
          </DialogDescription>
        </DialogHeader>
        <form
          className="space-y-4"
          onSubmit={(event) => {
            event.preventDefault();
            void submit();
          }}
        >
          <label className="block space-y-1.5">
            <span className="block text-caption font-medium">
              {t(($) => $.managed_connection.name)}
            </span>
            <Input
              value={name}
              required
              disabled={busy}
              onChange={(event) => setName(event.target.value)}
            />
          </label>
          {credentialFields}
          {setEnvironmentId && <div className="space-y-1.5">
            <p id={id} className="text-caption font-medium">
              {t(($) => $.managed_connection.environment)}
            </p>
            <div className="flex items-center gap-2">
              <Select
                items={
                  items?.map((item) => ({
                    value: item.id,
                    label: item.name,
                  })) ?? []
                }
                value={environmentId || null}
                onValueChange={(value) => {
                  setEnvironmentId(value ?? "");
                }}
                disabled={busy || !items?.length}
              >
                <SelectTrigger
                  className="min-w-0 flex-1"
                  aria-labelledby={id}
                >
                  <SelectValue
                    placeholder={t(($) => $.managed_connection.select_environment)}
                  />
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false}>
                  {items?.map((item) => (
                    <SelectItem key={item.id} value={item.id}>
                      {item.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <IconButton
                type="button"
                size="icon"
                variant="outline"
                label={t(($) => $.managed_connection.refresh_catalog)}
                disabled={busy || !canLoad || loading}
                onClick={load}
              >
                <RefreshCw
                  aria-hidden="true"
                  className={cn(loading && "animate-spin motion-reduce:animate-none")}
                />
              </IconButton>
            </div>
            {!canLoad ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.managed_connection.connect.environment_waiting)}
              </p>
            ) : catalogError ? (
              <p role="alert" className="text-caption text-destructive">
                {catalogError.message}
              </p>
            ) : succeeded && !items.length ? (
              <p role="status" className="text-caption text-muted-foreground">
                {emptyCatalogLabel}
              </p>
            ) : null}
          </div>}
          {extraFields}
          {error && (
            <p role="alert" className="text-caption text-destructive">
              {error.message}
            </p>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={busy}
              onClick={onClose}
            >
              {t(($) => $.managed_connection.cancel)}
            </Button>
            <Button type="submit" disabled={!canSubmit} aria-busy={busy}>
              {busy && <Loader2 aria-hidden="true" className="animate-spin motion-reduce:animate-none" />}
              {busy
                ? t(($) => $.managed_connection.checking)
                : t(($) => $.managed_connection.page.test_and_save)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
