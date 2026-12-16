// SPDX-License-Identifier: AGPL-3.0-or-later

import { apiFetch } from './api.js';
import {
  isPreferenceChange,
  preferenceFields,
  preferenceKeys,
  type PreferenceChoice,
  type PreferenceChanges as Changes,
  type PreferenceKey,
  type PreferenceValue,
} from './preferences.js';

type Overrides = Partial<Record<PreferenceKey, PreferenceValue>>;
type Value = PreferenceValue | null;
type Edit = { original: Value; value: Value; rejection?: string; failed?: boolean };
type Draft = Partial<Record<PreferenceKey, Edit>>;
type Conflict = { key: PreferenceKey; local: Value; saved: Value };
type Snapshot = { revision: string; overrides: Overrides };

class PreferenceFieldError extends Error {
  constructor(
    readonly key: PreferenceKey,
    message: string,
  ) {
    super(message);
  }
}

function readOverrides(raw: unknown): Overrides {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw))
    throw new Error('Invalid account preference overrides');
  const overrides: Overrides = {};
  for (const [key, value] of Object.entries(raw)) {
    // A newer server can return fields this client does not edit.
    if (!Object.hasOwn(preferenceFields, key)) continue;
    if (!isPreferenceChange(key, value) || value === null)
      throw new Error('Invalid preference value');
    overrides[key as PreferenceKey] = value;
  }
  return overrides;
}

function compareDraft(draft: Draft, overrides: Overrides) {
  const changes: Changes = {};
  const statuses: Partial<Record<PreferenceKey, PreferenceChoice['saveStatus']>> = {};
  const conflicts: Conflict[] = [];
  const rejections: { key: PreferenceKey; message: string }[] = [];
  for (const key of preferenceKeys) {
    const edit = draft[key];
    if (!edit) continue;
    const saved = overrides[key] ?? null;
    if (edit.rejection) {
      statuses[key] = 'rejected';
      rejections.push({ key, message: edit.rejection });
    } else if (saved !== edit.original) {
      statuses[key] = 'conflict';
      conflicts.push({ key, local: edit.value, saved });
    } else if (edit.failed) {
      statuses[key] = 'save-error';
    } else {
      statuses[key] = 'saving';
      changes[key] = edit.value;
    }
  }
  return { changes, statuses, conflicts, rejections };
}

function confirms(snapshot: Snapshot, changes: Changes) {
  return preferenceKeys.every(
    (key) => changes[key] === undefined || (snapshot.overrides[key] ?? null) === changes[key],
  );
}

/** Each account owns its snapshot, pending edits and requests until the identity changes. */
export class AccountPreferences {
  loadStatus = $state<'loading' | 'ready' | 'load-error'>('loading');
  private snapshot = $state.raw<Snapshot | null>(null);
  private draft = $state.raw<Draft>({});
  private comparison = $derived(compareDraft(this.draft, this.snapshot?.overrides ?? {}));
  // Retain the sent values until a verified snapshot tells us whether the write committed.
  private sent: Changes = {};
  private running = false;
  private paused = false;
  private refreshQueued = false;
  private readonly lifetime = new AbortController();

  constructor(
    private readonly userId: number,
    private readonly onSaved: (keys: PreferenceKey[]) => void,
  ) {}

  private async request(patch?: { revision: string; changes: Changes }): Promise<Snapshot> {
    const options = patch
      ? {
          method: 'PATCH',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(patch),
        }
      : {};
    const response = await apiFetch('/preferences', {
      ...options,
      redirectOnForbidden: false,
      signal: this.lifetime.signal,
    });
    if (!response.ok) {
      if (patch && response.status === 400) {
        const problem = await response.json().catch(() => null);
        if (
          typeof problem?.field === 'string' &&
          Object.hasOwn(patch.changes, problem.field) &&
          typeof problem.error === 'string' &&
          problem.error.trim()
        ) {
          throw new PreferenceFieldError(problem.field as PreferenceKey, problem.error);
        }
      }
      throw new Error('Account preferences request failed', { cause: response.status });
    }
    const body = await response.json();
    if (body?.user_id !== this.userId || typeof body.revision !== 'string' || !body.revision) {
      throw new Error('Invalid account preference snapshot');
    }
    this.lifetime.signal.throwIfAborted();
    return { revision: body.revision, overrides: readOverrides(body.overrides) };
  }

  get conflicts() {
    return this.comparison.conflicts;
  }

  get rejections() {
    return this.comparison.rejections;
  }

  get status() {
    if (this.loadStatus !== 'ready') return this.loadStatus;
    const statuses = Object.values(this.comparison.statuses);
    if (statuses.includes('saving')) return 'saving';
    if (statuses.includes('save-error')) return 'save-error';
    if (this.conflicts.length) return 'conflict';
    return this.rejections.length ? 'rejected' : 'ready';
  }

  canEdit(key: PreferenceKey) {
    const status = this.comparison.statuses[key];
    return this.loadStatus === 'ready' && status !== 'save-error' && status !== 'conflict';
  }

  read(key: PreferenceKey): PreferenceChoice {
    const edit = this.draft[key];
    if (!edit) return { value: this.snapshot?.overrides[key], temporary: false };
    return {
      value: edit.value ?? undefined,
      temporary: false,
      saveStatus: this.comparison.statuses[key],
    };
  }

  writeChanges(changes: Changes) {
    if (!this.snapshot || this.paused) return;
    const draft = { ...this.draft };
    for (const key of preferenceKeys) {
      const value = changes[key];
      if (value === undefined || !this.canEdit(key)) continue;
      const previous = draft[key];
      const original = previous ? previous.original : (this.snapshot.overrides[key] ?? null);
      draft[key] = { original, value };
    }
    this.draft = draft;
    if (!this.running) void this.sync(false);
  }

  resolve(key: PreferenceKey, keepLocal: boolean) {
    const conflict = this.conflicts.find((field) => field.key === key);
    if (!conflict || this.paused || this.loadStatus !== 'ready') return;
    const remaining = { ...this.draft };
    if (keepLocal) remaining[key] = { original: conflict.saved, value: conflict.local };
    else delete remaining[key];
    this.draft = remaining;
    void this.sync(false);
  }

  discard(key: PreferenceKey) {
    if (this.paused || !this.draft[key]?.rejection) return;
    const remaining = { ...this.draft };
    delete remaining[key];
    this.draft = remaining;
  }

  private accept(snapshot: Snapshot) {
    // A session check in progress must confirm the owner before acknowledging edits.
    if (this.paused) return;
    const remaining = { ...this.draft };
    const confirmed: PreferenceKey[] = [];
    for (const key of preferenceKeys) {
      const edit = remaining[key];
      if (!edit) continue;
      const saved = snapshot.overrides[key] ?? null;
      if (saved === edit.value) {
        delete remaining[key];
        confirmed.push(key);
      } else if (saved === this.sent[key]) {
        // A later edit made during this write starts from the value that was actually saved.
        remaining[key] = { ...edit, original: saved };
      }
    }
    this.sent = {};
    this.snapshot = snapshot;
    this.draft = remaining;
    if (confirmed.length) this.onSaved(confirmed);
  }

  private async saveBatch(revision: string, changes: Changes) {
    this.sent = changes;
    let stale = false;
    try {
      const saved = await this.request({ revision, changes });
      if (confirms(saved, changes)) {
        this.accept(saved);
        return 'confirmed';
      }
    } catch (error) {
      if (error instanceof PreferenceFieldError) {
        // The entire patch failed validation. Only the submitted value for this field is rejected.
        this.sent = {};
        const edit = this.draft[error.key];
        if (edit && edit.value === changes[error.key]) {
          this.draft = { ...this.draft, [error.key]: { ...edit, rejection: error.message } };
        }
        return 'rejected';
      }
      stale = error instanceof Error && error.cause === 409;
      if (stale) this.sent = {};
    }
    // A queued session check owns the next read. Otherwise verify the write against the account now.
    if (this.paused || this.refreshQueued) return 'unconfirmed';
    const latest = await this.request();
    this.accept(latest);
    if (confirms(latest, changes)) return 'confirmed';
    return stale ? 'stale' : 'unconfirmed';
  }

  // Keep failed values out of later patches until a retry checks the latest snapshot.
  private markFailed(changes: Changes) {
    const draft = { ...this.draft };
    for (const key of preferenceKeys) {
      const edit = draft[key];
      if (edit && changes[key] === edit.value && this.comparison.statuses[key] === 'saving')
        draft[key] = { ...edit, failed: true };
    }
    this.draft = draft;
  }

  private async saveChanges() {
    let rebased = false;
    while (!this.paused && !this.refreshQueued && this.snapshot) {
      const changes = this.comparison.changes;
      if (!Object.keys(changes).length) return;
      const result = await this.saveBatch(this.snapshot.revision, changes);
      if (result === 'confirmed' || result === 'rejected') continue;
      // Reapply independent edits once. A continuously changing account can be retried by the user.
      if (result === 'stale' && !rebased) rebased = true;
      else if (!this.paused && !this.refreshQueued) this.markFailed(changes);
    }
  }

  private async sync(readFirst: boolean) {
    if (this.lifetime.signal.aborted || this.paused) return;
    if (this.running) {
      this.refreshQueued ||= readFirst;
      return;
    }
    this.running = true;
    try {
      if (readFirst) {
        this.accept(await this.request());
        if (!this.paused && !this.refreshQueued) this.loadStatus = 'ready';
      }
      await this.saveChanges();
    } catch {
      if (!this.lifetime.signal.aborted) {
        this.loadStatus = 'load-error';
        this.markFailed(this.comparison.changes);
      }
    } finally {
      this.running = false;
      if (this.refreshQueued) {
        this.refreshQueued = false;
        void this.sync(true);
      }
    }
  }

  pause() {
    this.paused = true;
  }

  load() {
    this.paused = false;
    this.loadStatus = 'loading';
    return this.retry();
  }

  retry(key?: PreferenceKey) {
    if (this.loadStatus === 'load-error') this.loadStatus = 'loading';
    const draft = { ...this.draft };
    for (const field of preferenceKeys) {
      const edit = draft[field];
      if (edit?.failed && (!key || field === key)) draft[field] = { ...edit, failed: false };
    }
    this.draft = draft;
    return this.sync(true);
  }

  close() {
    this.paused = true;
    this.lifetime.abort();
  }
}
