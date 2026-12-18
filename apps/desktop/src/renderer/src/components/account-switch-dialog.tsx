import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { useT } from "@multica/views/i18n";

export interface DesktopAccountSwitchDialogProps {
  open: boolean;
  currentEmail: string;
  targetEmail: string;
  switching?: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}

export function DesktopAccountSwitchDialog({
  open,
  currentEmail,
  targetEmail,
  switching = false,
  onCancel,
  onConfirm,
}: DesktopAccountSwitchDialogProps) {
  const { t } = useT("auth");

  return (
    <AlertDialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen && !switching) onCancel();
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {t(($) => $.desktop.account_switch.title)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t(($) => $.desktop.account_switch.description, {
              currentEmail,
              targetEmail,
            })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <div className="rounded-lg border bg-muted/50 px-3.5 py-2.5">
          <p className="text-caption text-muted-foreground">
            {t(($) => $.desktop.account_switch.target_label)}
          </p>
          <p
            data-testid="account-switch-target-email"
            className="mt-0.5 text-body font-medium text-foreground break-all"
          >
            {targetEmail}
          </p>
        </div>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={switching} onClick={onCancel}>
            {t(($) => $.desktop.account_switch.cancel)}
          </AlertDialogCancel>
          <AlertDialogAction disabled={switching} onClick={onConfirm}>
            {switching
              ? t(($) => $.desktop.account_switch.switching)
              : t(($) => $.desktop.account_switch.confirm)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
