<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { MediaQuery } from 'svelte/reactivity';
  import { beforeNavigate, goto } from '$app/navigation';
  import { resolve } from '$app/paths';
  import { page } from '$app/state';
  import { Badge } from '@nogon/components/ui/badge';
  import { Button } from '@nogon/components/ui/button';
  import { Input } from '@nogon/components/ui/input';
  import { toast } from '@nogon/components/ui/sonner';
  import * as Tooltip from '@nogon/components/ui/tooltip';
  import * as Dialog from '@nogon/components/ui/dialog';
  import { ChevronDown, Search, TriangleAlert } from '@lucide/svelte';
  import { redirectToAuth } from '#lib/auth-navigation.js';
  import SettingsField from '#lib/components/SettingsField.svelte';
  import SettingsAccess from '#lib/components/SettingsAccess.svelte';
  import { SettingsWorkflow } from '#lib/settings-workflow.svelte.js';
  import {
    categoryLabels,
    choiceLabel,
    findSettings,
    groupSettings,
    resolveSettingsDraft,
    describeActiveValue,
    describeDraftValue,
    sameSetting,
    type SettingCondition,
  } from '#lib/settings.js';

  const workflow = new SettingsWorkflow({
    onLoginRequired: redirectToAuth,
    onSaved: (subject) =>
      toast.success(`Saved ${subject} for this instance.`, { id: 'settings-save' }),
    onEditorClosed: async ({ path, index }) => {
      // Wait until the control is enabled again before returning keyboard focus.
      await tick();
      document
        .getElementById(`setting-${path}-${index === null ? 'add' : `${index}-edit`}`)
        ?.focus();
    },
  });
  const settings = $derived(workflow.settings);
  const review = $derived(workflow.review);
  const access = $derived(workflow.access);
  const editor = $derived(workflow.editor);
  const editCount = $derived(workflow.editedPaths.size);
  let searchQuery = $state('');
  let summaryOpen = $state(false);
  const sidebarLayout = new MediaQuery('(min-width: 64rem)');
  const categories = $derived([...new Set(settings?.fields.map((field) => field.category) ?? [])]);
  const settingsUrl = $derived(page.shallow?.url ?? page.url);
  const requestedCategory = $derived(settingsUrl.searchParams.get('tab') ?? 'app');
  const category = $derived(
    categories.includes(requestedCategory) ? requestedCategory : (categories[0] ?? 'app'),
  );
  $effect(() => {
    if (!workflow.dirty) summaryOpen = false;
  });
  const pendingValues = $derived(
    new Map(settings?.pending?.values?.map((value) => [value.path, value]) ?? []),
  );
  const pendingSettings = $derived(resolveSettingsDraft(settings?.fields ?? [], pendingValues, {}));
  const pendingChanges = $derived.by(() => {
    if (!pendingValues.size) return pendingValues;
    const active = resolveSettingsDraft(settings?.fields ?? [], workflow.values, {});
    // Older servers omit changed_paths. Only the server can compare hidden values.
    const paths = settings?.pending?.changed_paths;
    const changed = paths && new Set(paths);
    return new Map(
      [...pendingValues].filter(
        ([path, pending]) =>
          (changed ? changed.has(path) : !sameSetting(workflow.values.get(path), pending)) ||
          active.unavailable.has(path) !== pendingSettings.unavailable.has(path),
      ),
    );
  });
  const localConfigFilename = $derived(
    [...(settings?.pending?.values ?? []), ...(settings?.values ?? [])]
      .find((value) => value.source.kind === 'file' && value.source.name)
      ?.source.name?.split(/[\\/]/)
      .pop(),
  );
  // Keep rows with a pending change or an actionable error available for review.
  const visibleFields = $derived(
    settings?.fields.filter(
      (field) =>
        !workflow.draft.unavailable.has(field.path) ||
        field.available_when?.message ||
        pendingChanges.has(field.path) ||
        workflow.draft.edits[field.path] ||
        workflow.conflicts[field.path] ||
        workflow.errors.some((error) => error.path === field.path),
    ) ?? [],
  );
  const groups = $derived(groupSettings(visibleFields, category));
  const matches = $derived(findSettings(settings?.fields ?? [], searchQuery));

  onMount(() => {
    void workflow.load();
    return () => workflow.close();
  });

  beforeNavigate((navigation) => {
    if (navigation.shallow && navigation.to?.url.pathname === page.url.pathname) return;
    const warning = workflow.leaveWarning;
    if (navigation.willUnload || !warning) return;
    if (window.confirm(warning)) workflow.leaveSave();
    else navigation.cancel();
  });

  function beforeUnload(event: BeforeUnloadEvent) {
    if (!workflow.dirty && !access) return;
    event.preventDefault();
    event.returnValue = '';
  }

  function tabErrors(tab: string) {
    return [
      ...workflow.errors,
      ...Object.entries(workflow.conflicts).map(([path, message]) => ({ path, message })),
    ].filter((error) => error.path.split('.')[0] === tab);
  }

  function categoryUrl(next: string, hash?: string) {
    const url = new URL(settingsUrl.href);
    if (next === 'app') url.searchParams.delete('tab');
    else url.searchParams.set('tab', next);
    if (hash !== undefined) url.hash = hash;
    return url.href;
  }

  function selectCategory(next: string) {
    searchQuery = '';
    const url = categoryUrl(next);
    if (url !== settingsUrl.href) void goto(url, { shallow: true });
  }

  async function followSettingLink(
    event: MouseEvent & { currentTarget: HTMLAnchorElement },
    controlId?: string,
  ) {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    const { href, hash } = event.currentTarget;
    searchQuery = '';
    if (href !== settingsUrl.href) await goto(href, { shallow: true });
    await tick();
    const row = document.getElementById(decodeURIComponent(hash.slice(1)));
    const member = controlId ? document.getElementById(controlId) : null;
    const control =
      member ??
      row?.querySelector<HTMLElement>(
        'input:enabled, select:enabled, textarea:enabled, button[role="switch"]:enabled, button[id$="-add"]:enabled',
      );
    (control ?? row)?.focus();
  }

  function tabKeydown(event: KeyboardEvent, index: number) {
    let next = index;
    switch (event.key) {
      case sidebarLayout.current ? 'ArrowDown' : 'ArrowRight':
        next = (index + 1) % categories.length;
        break;
      case sidebarLayout.current ? 'ArrowUp' : 'ArrowLeft':
        next = (index + categories.length - 1) % categories.length;
        break;
      case 'Home':
        next = 0;
        break;
      case 'End':
        next = categories.length - 1;
        break;
      default:
        return;
    }
    event.preventDefault();
    selectCategory(categories[next]);
    document.getElementById(`tab-${categories[next]}`)?.focus();
  }
</script>

<svelte:head><title>Instance settings | Nogon</title></svelte:head>
<svelte:window onbeforeunload={beforeUnload} onpagehide={() => workflow.leaveSave()} />

{#snippet requirements(condition: SettingCondition, ancestors: string[])}
  {#each condition.any_of as path, index}
    {const prerequisite = $derived(settings?.fields.find((field) => field.path === path))}
    {#if index > 0}
      or
    {/if}
    {#if prerequisite && !workflow.draft.unavailable.has(path)}
      <a
        href={categoryUrl(prerequisite.category, `setting-${path}-row`)}
        onclick={followSettingLink}
        class="text-nogon-indigo underline underline-offset-2"
      >
        {prerequisite.label}
      </a>
    {:else}
      {prerequisite?.label ?? path}
      {#if prerequisite?.available_when && !ancestors.includes(path)}
        (requires {@render requirements(prerequisite.available_when, [...ancestors, path])})
      {/if}
    {/if}
    {#if condition.values?.length && prerequisite}
      set to {condition.values.map((value) => choiceLabel(prerequisite.schema, value)).join(' or ')}
    {/if}
  {/each}
{/snippet}

<div class="bg-page-bg text-text-brand flex min-h-0 flex-1 flex-col">
  <div class="flex min-h-0 w-full flex-1 flex-col pt-5">
    <div class="flex shrink-0 flex-col px-4 md:px-6">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <h2 class="font-space text-2xl font-bold tracking-tight">Instance settings</h2>
        {#if !workflow.denied && !access}
          <div class="flex flex-wrap items-center gap-3">
            <a
              href={resolve('/preferences')}
              class="text-nogon-indigo text-sm underline underline-offset-2"
            >
              My preferences
            </a>
            <Button
              type="button"
              variant="outline"
              disabled={workflow.busy}
              onclick={() => workflow.refresh()}
              size="sm"
            >
              Refresh settings
            </Button>
          </div>
        {/if}
      </div>
      {#if settings && !workflow.denied && !access}
        <search class="my-2 w-full max-w-xl">
          <div class="relative">
            <Search
              aria-hidden="true"
              class="text-text-brand-muted pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2"
            />
            <Input
              type="search"
              aria-label="Find a setting"
              placeholder="Find a setting"
              class="pl-9"
              bind:value={searchQuery}
            />
          </div>
          <p
            aria-live="polite"
            class={searchQuery.trim() && !matches.length
              ? 'text-text-brand-muted p-2 text-sm'
              : 'sr-only'}
          >
            {#if searchQuery.trim()}
              {matches.length
                ? `${matches.length} matching ${matches.length === 1 ? 'setting' : 'settings'}`
                : 'No matching settings.'}
            {/if}
          </p>
          {#if matches.length}
            <ul
              aria-label="Matching settings"
              class="border-border-brand-muted bg-card-surface mt-1 max-h-[30dvh] overflow-y-auto overscroll-contain border text-sm"
            >
              {#each matches as match (match.path)}
                {const field = $derived(match.field)}
                {const requirement = $derived(
                  [match.availableWhen, field.available_when].find(
                    (condition) => !workflow.draft.isAvailable(condition),
                  ),
                )}
                {#snippet resultLabel()}
                  <span class="font-medium">{match.label}</span>
                  <span class="text-text-brand-muted block text-xs break-words">
                    {categoryLabels[field.category] ?? field.category} · {match.path}
                  </span>
                {/snippet}
                <li>
                  {#if requirement}
                    <div class="px-3 py-2">
                      {@render resultLabel()}
                      <p class="mt-1 text-sm">
                        Requires {@render requirements(requirement, [field.path])}
                      </p>
                    </div>
                  {:else}
                    <a
                      href={categoryUrl(field.category, `setting-${field.path}-row`)}
                      onclick={(event) => followSettingLink(event, match.controlId)}
                      class="hover:bg-muted-surface focus-visible:bg-muted-surface block px-3 py-2"
                    >
                      {@render resultLabel()}
                    </a>
                  {/if}
                </li>
              {/each}
            </ul>
          {/if}
        </search>
      {/if}
      {#if workflow.problem || workflow.errors.length}<div
          role="alert"
          class="text-nogon-rose my-2 text-sm"
        >
          <p>
            {workflow.problem ||
              'Please correct the highlighted settings.'}{workflow.needsRefresh && workflow.dirty
              ? ' Your draft is still here.'
              : ''}
          </p>
          {#if workflow.errors.length}
            <ul class="max-h-[25dvh] list-disc space-y-1 overflow-y-auto pl-5">
              {#each workflow.errors as error}
                {const field = $derived(
                  settings?.fields.find((field) => field.path === error.path),
                )}
                <li>
                  {#if field && workflow.values.has(field.path)}
                    <a
                      href={categoryUrl(field.category, `setting-${field.path}-row`)}
                      onclick={followSettingLink}
                      class="underline underline-offset-2"
                    >
                      {field.label}: {error.message}
                    </a>
                  {:else}
                    {error.message}
                  {/if}
                </li>
              {/each}
            </ul>
          {/if}
        </div>{/if}
      {#if !settings || workflow.denied}
        <p role="status" class="text-text-brand-muted my-2 text-sm">{workflow.statusMessage}</p>
      {/if}
    </div>
    {#if access}
      <SettingsAccess {...access} onFinished={(outcome) => workflow.finishAccess(outcome)} />
    {:else if settings && !workflow.denied}
      <div class="border-border-brand-muted flex min-h-0 flex-1 flex-col lg:flex-row lg:border-t">
        <div
          role="tablist"
          aria-label="Configuration categories"
          aria-orientation={sidebarLayout.current ? 'vertical' : 'horizontal'}
          class="border-border-brand-muted flex shrink-0 gap-1 overflow-x-auto border-b px-4 py-2 md:px-6 lg:w-56 lg:flex-col lg:overflow-x-hidden lg:overflow-y-auto lg:border-r lg:border-b-0 lg:p-3"
        >
          {#each categories as item, index}
            {const count = $derived(tabErrors(item).length)}
            {const unsavedCount = $derived(
              settings.fields.filter(
                (field) => field.category === item && workflow.editedPaths.has(field.path),
              ).length,
            )}
            {const unsavedDescription = $derived(`Number of unsaved items: ${unsavedCount}`)}
            <div class="relative shrink-0">
              <button
                type="button"
                role="tab"
                id={`tab-${item}`}
                aria-controls={`panel-${item}`}
                aria-selected={category === item}
                aria-describedby={unsavedCount ? `tab-${item}-unsaved` : undefined}
                tabindex={category === item ? 0 : -1}
                onclick={() => selectCategory(item)}
                onkeydown={(event) => tabKeydown(event, index)}
                class="font-inter hover:bg-muted-surface w-full cursor-pointer border-b-2 px-3 py-2 text-sm whitespace-nowrap transition-colors lg:border-b-0 lg:border-l-2 lg:py-3 lg:text-left lg:whitespace-normal {unsavedCount
                  ? 'pr-12'
                  : ''} {category === item
                  ? 'border-nogon-indigo text-text-brand lg:bg-nogon-indigo/10 font-semibold'
                  : 'text-text-brand-muted border-transparent font-medium'}"
              >
                {categoryLabels[item] ?? item}{count
                  ? ` (${count} ${count === 1 ? 'error' : 'errors'})`
                  : ''}
              </button>
              {#if unsavedCount}
                <span id={`tab-${item}-unsaved`} hidden>{unsavedDescription}</span>
                <Tooltip.Provider delayDuration={0}>
                  <Tooltip.Root>
                    <Tooltip.Trigger
                      aria-label={`Unsaved items in ${categoryLabels[item] ?? item}`}
                      aria-describedby={`tab-${item}-unsaved`}
                      tabindex={category === item ? 0 : -1}
                      class="focus-visible:outline-ring absolute top-1/2 right-3 -translate-y-1/2 cursor-help outline-none focus-visible:outline-2 focus-visible:outline-offset-2"
                    >
                      <Badge
                        variant="outline"
                        aria-hidden="true"
                        class="border-nogon-indigo/30 bg-nogon-indigo/10 text-text-brand min-w-5 px-1.5 tabular-nums"
                      >
                        {unsavedCount}
                      </Badge>
                    </Tooltip.Trigger>
                    <Tooltip.Content role="tooltip" side="bottom" sideOffset={6}>
                      {unsavedDescription}
                    </Tooltip.Content>
                  </Tooltip.Root>
                </Tooltip.Provider>
              {/if}
            </div>
          {/each}
        </div>
        <form
          class="flex min-h-0 min-w-0 flex-1 flex-col"
          onsubmit={(event) => {
            event.preventDefault();
            void workflow.save(page.url.href);
          }}
          novalidate
        >
          <div
            role="tabpanel"
            id={`panel-${category}`}
            aria-labelledby={`tab-${category}`}
            tabindex="0"
            class="bg-page-bg min-h-0 flex-1 overflow-y-auto p-4 focus:outline-none md:p-6"
          >
            <div class="w-full max-w-5xl">
              {#if settings?.pending}
                <div
                  role="alert"
                  aria-labelledby="configuration-warning-title"
                  class="mb-4 flex items-start gap-3 border border-l-4 border-amber-500 bg-amber-50 p-4 text-sm text-amber-950 dark:bg-amber-950/40 dark:text-amber-100"
                >
                  <TriangleAlert
                    class="mt-0.5 size-5 shrink-0 text-amber-700 dark:text-amber-400"
                    aria-hidden="true"
                  />
                  <div class="min-w-0 space-y-2">
                    <h3 id="configuration-warning-title" class="text-base font-semibold">
                      {settings.pending.status === 'changed'
                        ? 'Configuration changes not applied'
                        : 'Configuration could not be loaded'}
                    </h3>
                    {#if settings.pending.status === 'changed'}
                      <p>
                        The local configuration file{#if localConfigFilename}
                          {' '}(<code>{localConfigFilename}</code>){/if} has changed and needs to be reloaded.
                      </p>
                      <Button
                        type="button"
                        class="bg-amber-400 text-amber-950 hover:bg-amber-300"
                        disabled={workflow.busy}
                        onclick={() => workflow.reload()}
                      >
                        Reload configuration
                      </Button>
                    {:else}
                      <p>
                        {settings.pending.status === 'unreadable'
                          ? 'The configuration file cannot be read.'
                          : 'The configuration file contains invalid settings.'} Nogon is still using
                        the previously loaded settings. Fix the file, then refresh settings.
                      </p>
                    {/if}
                  </div>
                </div>
              {/if}
              {#each tabErrors(category).filter((error) => !settings?.fields.some((field) => field.path === error.path)) as error}<p
                  class="text-nogon-rose my-2 text-sm"
                >
                  {error.path}: {error.message}
                </p>{/each}
              <div class="space-y-6">
                {#if category === 'semantic_search'}
                  <p class="text-text-brand-muted text-sm">
                    Saving does not start reindexing or test the embedding endpoint. Run <code>
                      nogon reindex
                    </code> to rebuild existing embeddings when needed. Ranking and query settings apply
                    without reindexing.
                  </p>
                {:else if category === 'extractors'}
                  <p class="text-text-brand-muted text-sm">
                    Changes apply to future extraction. Fetch documents again to update previously
                    extracted content.
                  </p>
                {/if}
                {#each groups as group, index (group.label)}
                  <section
                    aria-labelledby={group.label ? `${category}-group-${index}` : undefined}
                    class="border-border-brand-muted bg-card-surface border"
                  >
                    {#if group.label}
                      <div class="border-border-brand-muted border-b px-4 py-4 md:px-6">
                        <h3
                          id={`${category}-group-${index}`}
                          class="font-space text-text-brand text-lg font-semibold tracking-tight"
                        >
                          {group.label}
                        </h3>
                      </div>
                    {/if}
                    <div>
                      {#each group.fields as field (field.path)}
                        {const active = $derived(workflow.values.get(field.path))}
                        {const pending = $derived(pendingChanges.get(field.path))}
                        {const available = $derived(!workflow.draft.unavailable.has(field.path))}
                        {const pendingAvailable = $derived(
                          !pendingSettings.unavailable.has(field.path),
                        )}
                        {#if active}<SettingsField
                            {field}
                            {active}
                            {available}
                            isAvailable={workflow.draft.isAvailable}
                            {...workflow.fieldState(field.path)}
                            onEditor={(item) => workflow.changeEditor(item)}
                            onDone={(value) => workflow.finishItem(field.path, value)}
                            onRemove={(value, previous) =>
                              workflow.removeItem(field.path, value, previous)}
                            onUndoRemoval={() => workflow.undoRemoval()}
                            onEdit={(edit) => workflow.update(field.path, edit)}
                          />{/if}
                        {#if pending}
                          <SettingsField
                            {field}
                            active={pending}
                            available={pendingAvailable}
                            isAvailable={pendingSettings.isAvailable}
                            preview
                            onEdit={() => {}}
                          />
                        {/if}
                      {/each}
                    </div>
                  </section>
                {/each}
              </div>
            </div>
          </div>
          <div
            role="group"
            aria-label="Settings actions"
            class="shrink-0 border-t px-4 py-3 md:px-6 {workflow.dirty
              ? 'border-nogon-indigo/50 bg-nogon-indigo/5'
              : 'border-border-brand-muted bg-page-bg'}"
          >
            <div
              class="flex w-full max-w-5xl flex-col gap-3 sm:flex-row sm:items-center sm:justify-between"
            >
              <div class="min-w-0 sm:flex-1">
                {#if editor}
                  <p class="text-text-brand text-sm">
                    {workflow.visibleEditor
                      ? 'Finish or cancel the open item before saving.'
                      : 'This unfinished item is hidden. Restore its prerequisite to keep editing, or cancel the item to edit another. Saving discards the unfinished item.'}
                  </p>
                  <div class="flex flex-wrap gap-2">
                    {#if workflow.visibleEditor}<Button
                        type="button"
                        variant="link"
                        size="sm"
                        disabled={workflow.busy}
                        onclick={async () => {
                          if (!editor) return;
                          selectCategory(editor.path.split('.')[0]);
                          await tick();
                          document
                            .getElementById(`setting-${editor.path}`)
                            ?.scrollIntoView({ block: 'nearest' });
                        }}
                      >
                        Continue editing
                      </Button>{/if}
                    <Button
                      type="button"
                      variant="link"
                      size="sm"
                      disabled={workflow.busy}
                      onclick={() => workflow.changeEditor(null)}
                    >
                      Cancel edit
                    </Button>
                  </div>
                {/if}
                <div aria-live="polite" aria-atomic="true" class="text-sm">
                  {#if workflow.dirty}
                    <button
                      type="button"
                      aria-expanded={summaryOpen}
                      aria-controls="settings-draft-summary"
                      onclick={() => (summaryOpen = !summaryOpen)}
                      class="text-text-brand hover:text-nogon-indigo inline-flex min-h-8 cursor-pointer items-center gap-1.5 font-medium"
                    >
                      {editCount} unsaved {editCount === 1 ? 'change' : 'changes'}
                      <ChevronDown
                        aria-hidden="true"
                        class="size-4 {summaryOpen ? 'rotate-180' : ''}"
                      />
                    </button>
                  {:else}
                    <p class="text-text-brand-muted">No unsaved changes</p>
                  {/if}
                </div>
                <p
                  role="status"
                  class="text-text-brand-muted text-xs break-words {workflow.statusMessage
                    ? 'mt-1'
                    : ''}"
                >
                  {workflow.statusMessage}
                </p>
              </div>
              <div class="flex flex-wrap items-center justify-end gap-2 sm:shrink-0">
                <Button
                  type="button"
                  variant="ghost"
                  disabled={workflow.busy || !workflow.dirty}
                  onclick={() => workflow.discard()}
                  class="text-text-brand-secondary px-2 sm:px-3"
                >
                  Discard changes
                </Button>
                <Button
                  id="save-settings"
                  type="submit"
                  disabled={!workflow.canSave}
                  class="px-2 sm:px-4"
                >
                  Save and apply
                </Button>
              </div>
            </div>
            {#if workflow.dirty}
              <section
                id="settings-draft-summary"
                aria-label="Draft changes"
                hidden={!summaryOpen}
                class="border-border-brand-muted mt-2 max-h-[30dvh] w-full max-w-5xl overflow-y-auto overscroll-contain border-t py-2 text-sm [overflow-wrap:anywhere]"
              >
                {#if summaryOpen}
                  {#if workflow.draftRows.some(({ edit }) => edit)}
                    <p class="mb-1 font-medium">
                      {workflow.uninterruptedDraft
                        ? 'Service will stay available while saving.'
                        : 'Saving may briefly interrupt service.'}
                    </p>
                  {/if}
                  <ul class="divide-border-brand-muted divide-y">
                    {#each workflow.draftRows as { path, field, active, edit } (path)}
                      <li class="space-y-1 py-2">
                        <div class="font-medium">
                          {#if field}
                            <span class="text-text-brand-muted">
                              {categoryLabels[field.category] ?? field.category} /
                            </span>
                            {#if active}
                              <a
                                href={categoryUrl(field.category, `setting-${path}-row`)}
                                onclick={followSettingLink}
                                class="text-nogon-indigo underline underline-offset-2"
                              >
                                {field.label}
                              </a>
                            {:else}
                              {field.label}
                            {/if}
                          {:else}
                            {path}
                          {/if}
                        </div>
                        {#if field && active}
                          <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">
                            <dt class="text-text-brand-muted">Current</dt>
                            <dd class="whitespace-pre-wrap">
                              {describeActiveValue(field, active)}
                            </dd>
                            {#if edit}
                              <dt class="text-text-brand-muted">Proposed</dt>
                              <dd class="whitespace-pre-wrap">
                                {describeDraftValue(field, edit, !!workflow.conflicts[path])}
                              </dd>
                            {/if}
                          </dl>
                        {/if}
                        {#if workflow.conflicts[path]}<p>{workflow.conflicts[path]}</p>{/if}
                        {#if workflow.visibleEditor?.path === path}<p>
                            Unfinished item. Finish editing to include it in the draft.
                          </p>{/if}
                      </li>
                    {/each}
                  </ul>
                {/if}
              </section>
            {/if}
          </div>
        </form>
      </div>
    {/if}
  </div>
</div>

<Dialog.Root
  open={review !== null}
  onOpenChange={(open) => {
    if (!open) workflow.cancelReview();
  }}
>
  <Dialog.Content
    showCloseButton={false}
    class="border-border-brand bg-card-surface max-h-[calc(100dvh-2rem)] overflow-y-auto"
    onOpenAutoFocus={(event) => {
      event.preventDefault();
      document.getElementById('cancel-sensitive-settings')?.focus();
    }}
    onCloseAutoFocus={(event) => {
      event.preventDefault();
      void tick().then(() => document.getElementById('save-settings')?.focus());
    }}
  >
    <Dialog.Header>
      <Dialog.Title>Review sensitive changes</Dialog.Title>
      <Dialog.Description>
        Review the complete draft before applying it.
        {#if review?.mode !== 'acknowledge'}You will need to confirm working access separately after
          activation.{/if}
      </Dialog.Description>
    </Dialog.Header>
    {#if review}
      <dl class="space-y-3 text-sm">
        {#each review.changes as change}
          <div class="border-border-brand-muted space-y-1 border-b pb-3 [overflow-wrap:anywhere]">
            <dt class="font-medium">
              {settings?.fields.find((field) => field.path === change.path)?.label ?? change.path}
            </dt>
            <dd>Before: {change.before}</dd>
            <dd>After: {change.after}</dd>
          </div>
        {/each}
      </dl>
      <ul class="list-disc space-y-2 pl-5 text-sm [overflow-wrap:anywhere]">
        {#each review.consequences as consequence}<li>{consequence}</li>{/each}
      </ul>
      {#if review.destination_url}
        <p class="text-sm [overflow-wrap:anywhere]">Destination: {review.destination_url}</p>
      {/if}
    {/if}
    <Dialog.Footer>
      <Button
        id="cancel-sensitive-settings"
        type="button"
        variant="outline"
        onclick={() => workflow.cancelReview()}
      >
        Cancel
      </Button>
      <Button type="button" onclick={() => workflow.confirmReview()}>
        Confirm sensitive changes
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
