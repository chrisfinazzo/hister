// SPDX-License-Identifier: AGPL-3.0-or-later

import { get } from 'svelte/store';
import { fetchConfig, resetConfig } from './api.js';
import { accessChangeInitiator, publicConfig } from './stores.js';
import { SettingsSave, type AccessConfirmation } from './settings-save.svelte.js';
import {
  canEditSetting,
  reloadConfiguration,
  resolveSettingsDraft,
  sameSetting,
  SettingsError,
  settingsRequest,
  type SettingEdit,
  type SettingError,
  type SettingItemEditor,
  type SettingRemoval,
  type SettingsDraft,
  type SettingsState,
} from './settings.js';

const activityMessages = {
  loading: 'Loading settings…',
  refreshing: 'Refreshing settings…',
  reloading: 'Reloading configuration. Service may be briefly interrupted…',
  checking: 'Checking item…',
  reconnecting: 'Reconnecting and reading active settings…',
};
type Activity = keyof typeof activityMessages | SettingsSave;
type EditingPhase = 'editing' | 'refresh-required';
type WorkflowState =
  | { phase: EditingPhase | 'denied' | 'closed' }
  | { phase: 'working'; activity: Activity; resume: EditingPhase }
  | { phase: 'access'; access: AccessConfirmation };

interface SettingsEvents {
  onLoginRequired: () => void;
  onSaved: (subject: string) => void;
  onEditorClosed: (item: SettingItemEditor) => void;
}

/** One visit owns the active revision, the local draft and any in-flight save. */
export class SettingsWorkflow {
  private state = $state<WorkflowState>({
    phase: 'working',
    activity: 'loading',
    resume: 'editing',
  });
  private readonly lifetime = new AbortController();
  private message = $state(activityMessages.loading);
  private edits = $state<Record<string, SettingEdit>>({});
  private removal = $state<SettingRemoval | null>(null);
  private activeSave = $derived(
    this.state.phase === 'working' && this.state.activity instanceof SettingsSave
      ? this.state.activity
      : null,
  );

  settings = $state.raw<SettingsState | null>(null);
  editor = $state<SettingItemEditor | null>(null);
  conflicts = $state<Record<string, string>>({});
  errors = $state<SettingError[]>([]);
  problem = $state('');

  readonly busy = $derived(this.state.phase === 'working');
  readonly denied = $derived(this.state.phase === 'denied');
  readonly needsRefresh = $derived(
    this.state.phase === 'refresh-required' ||
      (this.state.phase === 'working' && this.state.resume === 'refresh-required'),
  );
  readonly review = $derived(this.activeSave?.review ?? null);
  readonly access = $derived(this.state.phase === 'access' ? this.state.access : null);
  readonly statusMessage = $derived(this.activeSave?.message ?? this.message);

  readonly values = $derived(
    new Map(this.settings?.values.map((value) => [value.path, value]) ?? []),
  );
  readonly draft = $derived(
    resolveSettingsDraft(this.settings?.fields ?? [], this.values, this.edits),
  );
  readonly visibleEditor = $derived(
    this.editor && !this.draft.unavailable.has(this.editor.path) ? this.editor : null,
  );
  readonly editedPaths = $derived(
    new Set([
      ...Object.keys(this.draft.edits),
      ...(this.visibleEditor ? [this.visibleEditor.path] : []),
    ]),
  );
  readonly dirty = $derived(this.editedPaths.size > 0);
  readonly draftRows = $derived(
    Array.from(this.editedPaths, (path) => ({
      path,
      field: this.settings?.fields.find((field) => field.path === path),
      active: this.values.get(path),
      edit: this.draft.edits[path],
    })),
  );
  readonly uninterruptedDraft = $derived(
    this.draftRows.every(({ field, edit }) => !edit || field?.applies_without_reload),
  );
  private blocked = $derived(this.needsRefresh || !!this.settings?.pending);
  private hasConflicts = $derived(Object.keys(this.conflicts).length > 0);
  readonly canSave = $derived(
    this.state.phase === 'editing' &&
      !!this.settings &&
      this.dirty &&
      !this.visibleEditor &&
      !this.blocked &&
      !this.hasConflicts,
  );

  constructor(private readonly events: SettingsEvents) {}

  get leaveWarning() {
    if (this.access)
      return 'Leave Settings before confirming access? Any private confirmation code on this page will be lost. Without it, you may need to wait for automatic rollback instead of confirming or restoring settings.';
    if (this.activeSave?.submitted)
      return 'The save request has already been sent. Leave Settings before checking the result?';
    if (this.dirty || this.busy) return 'Leave Settings and discard unsaved changes?';
  }

  close() {
    this.lifetime.abort();
    this.activeSave?.cancel();
    accessChangeInitiator.set(null);
    this.clearDraft();
    this.settings = null;
    this.state = { phase: 'closed' };
  }

  leaveSave() {
    const operation = this.activeSave;
    if (!operation) return;
    operation.cancel();
    // The browser can restore this page from its navigation cache.
    if (operation.submitted) {
      this.state = { phase: 'refresh-required' };
      this.message = '';
      this.problem = 'Refresh settings to check the result of the submitted save.';
    } else {
      this.state = { phase: 'editing' };
      this.clearDraft();
      this.message = 'Unsaved changes discarded.';
    }
  }

  private beginWork(activity: Activity) {
    this.state = {
      phase: 'working',
      activity,
      resume: this.needsRefresh ? 'refresh-required' : 'editing',
    };
    this.problem = '';
    this.message = typeof activity === 'string' ? activityMessages[activity] : '';
    const operation = this.state;
    // Access confirmation, denial or a newer operation may have taken over.
    return () => {
      if (this.state === operation) this.state = { phase: operation.resume };
    };
  }

  private requireRefresh(required = true) {
    const phase = required ? 'refresh-required' : 'editing';
    if (this.state.phase === 'working') this.state.resume = phase;
    else if (this.state.phase === 'editing' || this.state.phase === 'refresh-required')
      this.state = { phase };
  }

  private clearDraft() {
    this.edits = {};
    this.editor = null;
    this.removal = null;
    this.conflicts = {};
    this.errors = [];
  }

  private denyAccess() {
    this.settings = null;
    this.clearDraft();
    this.state = { phase: 'denied' };
    this.problem = 'You do not have permission to configure this instance.';
    this.message = '';
  }

  // Only reads are retried. A disconnected save may already have committed.
  private async retryRead<T>(read: () => Promise<T>, signal = this.lifetime.signal): Promise<T> {
    for (let attempt = 0; ; attempt++) {
      signal.throwIfAborted();
      try {
        const result = await read();
        signal.throwIfAborted();
        return result;
      } catch (error) {
        const retryable =
          error instanceof TypeError ||
          (error instanceof SettingsError
            ? error.status === 503
            : error instanceof Error && error.cause === 503);
        if (!retryable || attempt >= 19 || signal.aborted) throw error;
        await new Promise((resolve) => setTimeout(resolve, 500));
      }
    }
  }

  private setActive(next: SettingsState) {
    const previous = this.values;
    this.settings = next;
    if (next.pending_access) {
      this.startAccess({
        destination: next.pending_access.destination_url,
        initial: next.pending_access,
      });
      return;
    }

    // Include hidden edits and open items even when they are absent from the submitted draft.
    const paths = new Set(Object.keys(this.edits));
    if (this.editor) paths.add(this.editor.path);
    for (const path of paths) {
      const field = next.fields.find((field) => field.path === path);
      const active = this.values.get(path);
      if (!field || !active || !canEditSetting(field, active)) {
        this.conflicts[path] =
          'This setting is no longer editable. Use the current value to remove your draft.';
      } else if (!sameSetting(previous.get(path), active)) {
        this.conflicts[path] =
          field.schema.sensitivity === 'none'
            ? 'The active setting changed. Review your draft before saving.'
            : 'Stored secret references changed. Use the current value and reapply your edits.';
      }
    }
    // A removal snapshot may contain references from the previous revision.
    this.removal = null;
  }

  private readSettings(signal = this.lifetime.signal) {
    return this.retryRead(() => settingsRequest<SettingsState>('', undefined, signal), signal);
  }

  private async readActive(signal = this.lifetime.signal) {
    const next = await this.readSettings(signal);
    await this.retryRead(() => {
      resetConfig();
      return fetchConfig();
    }, signal);
    this.setActive(next);
  }

  async load() {
    const finish = this.beginWork('loading');
    try {
      const config = await this.retryRead(() => fetchConfig());
      if (!config.canConfigure) {
        if (!config.authenticated && config.authMode !== 'none') this.events.onLoginRequired();
        else this.denyAccess();
        return;
      }
      const next = await this.readSettings();
      this.clearDraft();
      this.requireRefresh(false);
      this.setActive(next);
      this.message = '';
    } catch (error) {
      this.handleError(error);
    } finally {
      finish();
    }
  }

  async refresh() {
    if (this.busy || this.denied || this.access) return;
    if (!this.settings) {
      resetConfig();
      return this.load();
    }
    const finish = this.beginWork('refreshing');
    try {
      await this.refreshDraft('Settings refreshed.');
    } catch (error) {
      this.handleError(error);
      this.requireRefresh();
    } finally {
      finish();
    }
  }

  private async refreshDraft(result: string) {
    await this.readActive();
    this.errors = [];
    this.requireRefresh(false);
    this.message = this.hasConflicts
      ? `${result} Resolve the highlighted draft conflicts before saving.`
      : `${result} Your unsaved changes have been kept.`;
  }

  async reload() {
    if (this.busy || this.access || this.settings?.pending?.status !== 'changed') return;
    const finish = this.beginWork('reloading');
    let reloaded = false;
    try {
      await reloadConfiguration();
      reloaded = true;
      await this.refreshDraft('Configuration reloaded.');
    } catch (error) {
      this.handleError(error);
      this.requireRefresh();
      if (this.denied) return;
      if (reloaded) {
        this.problem =
          'Configuration was reloaded, but active settings could not be refreshed. Refresh settings before saving. If the server address or sign-in settings changed, reopen Nogon using the new connection settings.';
        return;
      }
      if (!(error instanceof SettingsError)) {
        this.problem =
          'The reload response was lost. The configuration may have been applied. Refresh settings to check the active values before continuing.';
      }
      await this.recoverActive(
        ' Active settings could not be read. If the server address or sign-in settings changed, reopen Nogon using the new connection settings.',
      );
    } finally {
      finish();
    }
  }

  // Read back an uncertain write without repeating it or unlocking another save.
  private async recoverActive(failure: string, signal = this.lifetime.signal) {
    try {
      await this.readActive(signal);
    } catch (error) {
      if (signal.aborted) return;
      if (error instanceof SettingsError && [401, 403].includes(error.status))
        this.handleError(error);
      else this.problem += failure;
    }
  }

  private handleError(error: unknown) {
    if (this.lifetime.signal.aborted) return;
    if (error instanceof SettingsError) {
      if (error.status === 403 || error.status === 401) {
        this.denyAccess();
      } else if (error.status === 409) {
        this.requireRefresh();
        this.problem =
          error.code === 'sources_changed'
            ? 'Configuration sources changed or cannot be read. Refresh settings to check the file changes.'
            : 'Settings changed since you opened this page. Refresh settings before saving again.';
      } else {
        this.errors = error.fields;
        this.problem = error.fields.length ? '' : error.message;
      }
    } else {
      this.problem = 'Could not reach the server. Please try again.';
    }
    this.message = '';
  }

  fieldState(path: string) {
    const conflict = this.conflicts[path];
    return {
      inputEdit: this.edits[path],
      edit: this.draft.edits[path] ?? (conflict ? this.edits[path] : undefined),
      conflict,
      errors: this.errors.filter((error) => error.path === path).map((error) => error.message),
      disabled: this.busy,
      editor: this.editor,
      removal: this.removal,
      blocked: this.blocked,
    };
  }

  update(path: string, edit?: SettingEdit) {
    this.dismissReview();
    if (this.editor?.path === path) this.editor = null;
    if (this.removal?.path === path) this.removal = null;
    if (edit) this.edits[path] = edit;
    else delete this.edits[path];
    delete this.conflicts[path];
    this.errors = this.errors.filter((error) => error.path !== path);
    if (!this.needsRefresh) this.problem = '';
    this.message = '';
  }

  changeEditor(next: SettingItemEditor | null) {
    const previous = this.editor;
    this.editor = next;
    if (!next && previous) {
      this.errors = this.errors.filter((error) => error.path !== previous.path);
      if (!this.edits[previous.path]) delete this.conflicts[previous.path];
      if (!this.needsRefresh) this.problem = '';
      this.events.onEditorClosed(previous);
    }
  }

  private collectionEdit(path: string, value: unknown): SettingEdit | undefined {
    return JSON.stringify(value) === JSON.stringify(this.values.get(path)?.value)
      ? undefined
      : { path, action: 'set', value };
  }

  async finishItem(path: string, value: unknown) {
    const item = this.editor;
    if (!this.settings || this.busy || this.blocked || this.conflicts[path] || item?.path !== path)
      return;
    const edit = this.collectionEdit(path, value);
    const itemEdits = { ...this.edits };
    if (edit) itemEdits[path] = edit;
    else delete itemEdits[path];
    const draft = resolveSettingsDraft(this.settings.fields, this.values, itemEdits);
    const finish = this.beginWork('checking');
    let otherErrors: SettingError[] = [];
    try {
      await settingsRequest(
        '/validate',
        {
          revision: this.settings.revision,
          edits: Object.values(draft.edits),
        },
        this.lifetime.signal,
      );
    } catch (error) {
      // Other fields can be corrected after finishing this item.
      if (
        error instanceof SettingsError &&
        error.status === 422 &&
        error.fields.length &&
        error.fields.every((field) => field.path && field.path !== path)
      ) {
        otherErrors = error.fields;
      } else {
        this.handleError(error);
        return;
      }
    } finally {
      finish();
    }
    if (this.editor !== item) return;
    this.update(path, edit);
    this.errors = otherErrors;
    this.message = 'Item ready. Save and apply activates your changes.';
    this.events.onEditorClosed(item);
  }

  removeItem(path: string, value: unknown, previous: unknown) {
    this.update(path, this.collectionEdit(path, value));
    this.removal = { path, value: previous };
  }

  undoRemoval() {
    if (!this.removal) return;
    this.update(this.removal.path, this.collectionEdit(this.removal.path, this.removal.value));
  }

  discard() {
    if (this.busy || !this.dirty) return;
    this.clearDraft();
    if (!this.needsRefresh) this.problem = '';
    this.message = 'Unsaved changes discarded.';
  }

  private dismissReview() {
    if (!this.review) return;
    this.activeSave?.cancel();
    this.state = { phase: 'editing' };
  }

  cancelReview() {
    if (!this.review) return;
    this.dismissReview();
    this.message = 'Sensitive changes were not applied. Your draft is still here.';
  }

  confirmReview() {
    if (this.review) this.activeSave?.confirm(this.currentDraft());
  }

  private currentDraft(): SettingsDraft {
    return {
      revision: this.settings!.revision,
      edits: $state.snapshot(Object.values(this.draft.edits)),
    };
  }

  async save(currentAddress: string) {
    if (!this.settings || !this.canSave) return;
    const draft = this.currentDraft();
    const operation = new SettingsSave(
      draft,
      this.settings.fields,
      this.uninterruptedDraft,
      currentAddress,
    );
    const finish = this.beginWork(operation);
    this.errors = [];
    try {
      const confirmation = await operation.result;
      if (operation.signal.aborted) return;
      if (confirmation) {
        if (confirmation.initial?.confirmation_token) accessChangeInitiator.set(get(publicConfig));
        this.startAccess(confirmation);
        return;
      }
      this.clearDraft();
      await this.readActive(operation.signal);
      if (operation.signal.aborted) return;
      this.message = 'Settings saved and applied.';
      const path = draft.edits[0].path;
      this.events.onSaved(
        draft.edits.length === 1
          ? `“${this.settings.fields.find((field) => field.path === path)?.label ?? path}”`
          : `${draft.edits.length} settings`,
      );
    } catch (error) {
      if (!operation.signal.aborted) await this.handleSaveError(operation, error);
    } finally {
      finish();
    }
  }

  private async handleSaveError(operation: SettingsSave, error: unknown) {
    this.handleError(error);
    if (error instanceof SettingsError && error.code === 'sources_changed') {
      try {
        await this.readActive(operation.signal);
        if (this.settings?.pending) this.problem = '';
      } catch (readError) {
        if (operation.signal.aborted) return;
        this.handleError(readError);
      }
      this.requireRefresh();
    }
    if (!operation.submitted || (error instanceof SettingsError && error.status < 500)) return;
    this.requireRefresh();
    if (operation.phase === 'saved') {
      this.problem =
        'Settings were saved, but active settings could not be refreshed. Refresh settings before making another change.';
      return;
    }
    if (!(error instanceof SettingsError))
      this.problem =
        'Nogon could not confirm the save. The change may have been applied. Refresh settings to check the active values before saving again.';
    else this.problem += ' Refresh settings before saving again.';
    await this.recoverActive(
      ' The server could not be reached to read active settings.',
      operation.signal,
    );
  }

  private startAccess(confirmation: AccessConfirmation) {
    this.clearDraft();
    this.state = { phase: 'access', access: confirmation };
    this.problem = '';
    this.message = '';
  }

  async finishAccess(outcome: 'confirmed' | 'cancelled' | 'ended') {
    const finish = this.beginWork('reconnecting');
    this.clearDraft();
    const result =
      outcome === 'confirmed'
        ? 'Settings confirmed and saved.'
        : outcome === 'cancelled'
          ? 'Previous settings restored.'
          : 'No access change is awaiting confirmation. Check the active settings before making another change.';
    try {
      await this.readActive();
      this.requireRefresh(false);
      this.problem = '';
      this.message = result;
      if (outcome === 'confirmed') this.events.onSaved('access settings');
    } catch {
      this.requireRefresh();
      this.message = '';
      this.problem = `${result} Reopen Nogon at ${outcome === 'confirmed' ? 'the confirmed' : 'the original'} address and sign in to read the active settings.`;
    } finally {
      if (!this.lifetime.signal.aborted) accessChangeInitiator.set(null);
      finish();
    }
  }
}
