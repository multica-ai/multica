"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { Trash2 } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { toast } from "sonner";
import { useAuthStore } from "@multica/core/auth";
import { api } from "@multica/core/api";
import { AvatarUploadControl } from "../../common/avatar-upload-control";
import { useT } from "../../i18n";
import { DeleteAccountDialog } from "./delete-account-dialog";
import { GitIdentitySection } from "./git-identity-section";
import { LinkedChatAccountsSection } from "./linked-chat-accounts-section";
import {
  SETTINGS_ANCHOR_ATTR,
  SettingsCard,
  SettingsRow,
  SettingsSaveState,
  SettingsSection,
  SettingsTab,
} from "./settings-layout";
import { TwoFactorSection } from "./two-factor-section";
import { useAutoSave } from "./use-auto-save";

const MAX_PROFILE_DESCRIPTION_LEN = 2000;

interface ProfileDraft {
  name: string;
  profileDescription: string;
}

function profilesEqual(left: ProfileDraft, right: ProfileDraft) {
  return left.name === right.name && left.profileDescription === right.profileDescription;
}

export function AccountTab() {
  const { t } = useT("settings");
  const user = useAuthStore((s) => s.user);
  const setUser = useAuthStore((s) => s.setUser);

  const [profileName, setProfileName] = useState(user?.name ?? "");
  const [profileDescription, setProfileDescription] = useState(
    user?.profile_description ?? "",
  );

  useEffect(() => {
    setProfileName(user?.name ?? "");
    setProfileDescription(user?.profile_description ?? "");
    // eslint-disable-next-line react-hooks/exhaustive-deps -- intentionally keyed on user identity
  }, [user?.id]);

  const [deleteDialog, setDeleteDialog] = useState({ open: false, session: 0 });
  const descriptionTooLong = profileDescription.length > MAX_PROFILE_DESCRIPTION_LEN;

  const draft = useMemo(
    () => ({ name: profileName, profileDescription }),
    [profileDescription, profileName],
  );
  const savedDraft = useMemo(
    () => ({
      name: user?.name ?? "",
      profileDescription: user?.profile_description ?? "",
    }),
    [user?.name, user?.profile_description],
  );
  const saveProfile = useCallback(
    async (next: ProfileDraft) => {
      const updated = await api.updateMe({
        name: next.name,
        profile_description: next.profileDescription,
      });
      setUser(updated);
    },
    [setUser],
  );
  const autoSave = useAutoSave({
    value: draft,
    savedValue: savedDraft,
    onSave: saveProfile,
    onError: (error) =>
      toast.error(
        error instanceof Error
          ? error.message
          : t(($) => $.account.toast_profile_failed),
      ),
    enabled: !!user && !!profileName.trim() && !descriptionTooLong,
    isEqual: profilesEqual,
  });

  return (
    <SettingsTab
      title={t(($) => $.page.tabs.profile)}
      scope="account"
      actions={
        <SettingsSaveState
          status={autoSave.status}
          savingLabel={t(($) => $.auto_save.saving)}
          savedLabel={t(($) => $.auto_save.saved)}
          errorLabel={t(($) => $.auto_save.failed)}
        />
      }
    >
      <SettingsSection>
        <SettingsCard>
          <SettingsRow
            anchor="avatar"
            label={t(($) => $.account.avatar_label)}
            size="none"
          >
            <div className="flex justify-start sm:justify-end">
              <AvatarUploadControl
                variant="user"
                value={user?.avatar_url ?? null}
                name={user?.name ?? ""}
                size={48}
                onUploaded={async (url) => {
                  try {
                    const updated = await api.updateMe({ avatar_url: url });
                    setUser(updated);
                  } catch (error) {
                    toast.error(
                      error instanceof Error
                        ? error.message
                        : t(($) => $.account.toast_avatar_failed),
                    );
                  }
                }}
              />
            </div>
          </SettingsRow>

          <SettingsRow
            anchor="name"
            label={t(($) => $.account.name_label)}
            size="text"
          >
            <Input
              type="text"
              name="profile-name"
              autoComplete="name"
              aria-label={t(($) => $.account.name_label)}
              value={profileName}
              onChange={(event) => setProfileName(event.target.value)}
              onBlur={autoSave.flush}
            />
          </SettingsRow>

          {user?.email ? (
            <SettingsRow
              label={t(($) => $.account.email_label)}
              size="text"
            >
              <Input
                type="email"
                readOnly
                aria-label={t(($) => $.account.email_label)}
                value={user.email}
                className="bg-muted/45 text-muted-foreground"
              />
            </SettingsRow>
          ) : null}
        </SettingsCard>
      </SettingsSection>

      {/* Personal bio / agent context — single source of truth, directly on canvas without double card border */}
      <SettingsSection
        anchor="about"
        title={t(($) => $.account.profile_description_label)}
        description={t(($) => $.account.profile_description_hint)}
      >
        <div
          {...{ [SETTINGS_ANCHOR_ATTR]: "about" }}
          className="scroll-mt-6"
        >
          <Textarea
            name="profile-description"
            autoComplete="off"
            aria-label={t(($) => $.account.profile_description_label)}
            value={profileDescription}
            onChange={(event) => setProfileDescription(event.target.value)}
            onBlur={autoSave.flush}
            placeholder={t(($) => $.account.profile_description_placeholder)}
            rows={4}
            maxLength={MAX_PROFILE_DESCRIPTION_LEN}
            aria-invalid={descriptionTooLong}
            className="resize-y bg-surface shadow-surface"
          />
          <div className="mt-1.5 flex items-center justify-end text-caption text-muted-foreground">
            <span
              className={
                descriptionTooLong
                  ? "shrink-0 tabular-nums text-destructive"
                  : "shrink-0 tabular-nums"
              }
              aria-live="polite"
            >
              {profileDescription.length}/{MAX_PROFILE_DESCRIPTION_LEN}
            </span>
          </div>
          {descriptionTooLong ? (
            <p className="mt-1 text-caption text-destructive">
              {t(($) => $.account.profile_description_too_long, {
                max: MAX_PROFILE_DESCRIPTION_LEN,
                count: profileDescription.length,
              })}
            </p>
          ) : null}
        </div>
      </SettingsSection>

      <GitIdentitySection />

      <LinkedChatAccountsSection />

      <TwoFactorSection />

      <SettingsSection title={t(($) => $.workspace.danger_zone)}>
        <SettingsCard>
          <SettingsRow
            anchor="delete-account"
            label={t(($) => $.account.delete.title)}
            description={t(($) => $.account.delete.description)}
          >
            <Button
              variant="outline"
              size="sm"
              className="border-destructive/35 text-destructive hover:bg-destructive-soft hover:text-destructive"
              onClick={() => setDeleteDialog((d) => ({ open: true, session: d.session + 1 }))}
            >
              <Trash2 className="size-3.5" aria-hidden="true" />
              {t(($) => $.account.delete.button)}
            </Button>
          </SettingsRow>
        </SettingsCard>
      </SettingsSection>

      <DeleteAccountDialog
        key={deleteDialog.session}
        open={deleteDialog.open}
        onOpenChange={(open) => setDeleteDialog((d) => ({ ...d, open }))}
      />
    </SettingsTab>
  );
}
