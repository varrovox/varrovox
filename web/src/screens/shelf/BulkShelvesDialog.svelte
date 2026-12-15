<script lang="ts">
  import { tick } from 'svelte';
  import { api, type BookSummary } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import {
    buildBulkTagsBody,
    computeBulkShelfCoverage,
    formatBulkSheetTitle,
  } from '../../lib/bulk';
  import { Button, Dialog, focusFirstInvalidField } from '../../lib/ui';
  import ShelfPicker from '../../shell/ShelfPicker.svelte';

  interface Props {
    open?: boolean;
    slugs: readonly string[];
    chosenBooks: readonly BookSummary[];
    allTags?: readonly string[];
    onOrganizationChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
    onDone?: (didChange: boolean) => void;
    onCancel?: () => void;
  }

  let {
    open = $bindable(false),
    slugs,
    chosenBooks,
    allTags = [],
    onOrganizationChanged,
    onNotify,
    onDone,
    onCancel,
  }: Props = $props();

  let customTag = $state('');
  let busyTag = $state('');
  let error = $state('');
  let bodyEl = $state<HTMLDivElement | null>(null);
  let backTick = $state(0);
  // Session-level coverage overrides so switches update immediately on success even while
  // the background library refresh is in flight (reset whenever the dialog reopens).
  let tagOverrides = $state<Record<string, 'all' | 'none'>>({});

  let didChange = false;
  let closedViaDone = false;

  $effect(() => {
    if (open) {
      customTag = '';
      busyTag = '';
      error = '';
      tagOverrides = {};
      didChange = false;
      closedViaDone = false;
    }
  });

  $effect(() => {
    void backTick;
    if (!open) return;
    return pushBackLayer(() => {
      if (busyTag) {
        backTick++;
        return;
      }
      open = false;
    });
  });

  let effectiveBooks = $derived.by(() => {
    const entries = Object.entries(tagOverrides);
    if (entries.length === 0) return chosenBooks;
    return chosenBooks.map((b) => {
      const next = new Set((b.tags || []).map((t) => t.trim().toLowerCase()).filter(Boolean));
      for (const [tag, state] of entries) {
        if (state === 'all') next.add(tag);
        else next.delete(tag);
      }
      return { ...b, tags: Array.from(next) };
    });
  });

  let coverage = $derived(
    computeBulkShelfCoverage(effectiveBooks, [...allTags, ...Object.keys(tagOverrides)])
  );

  async function applyTag(tag: string, enabled: boolean, busyKey: string) {
    if (busyTag) return;
    const action = enabled ? 'add_tags' : 'remove_tags';
    const built = buildBulkTagsBody(slugs, action, [tag]);
    if (!built.ok) {
      error = built.error;
      await tick();
      focusFirstInvalidField(bodyEl, 'input');
      return;
    }
    const cleanTag = built.body.tags![0];
    busyTag = busyKey;
    error = '';
    try {
      const res = await api.bulkOrganizeBooks(built.body);
      const count = res.updated;
      didChange = true;
      tagOverrides = { ...tagOverrides, [cleanTag]: enabled ? 'all' : 'none' };
      onOrganizationChanged?.();
      onNotify(
        enabled
          ? `Added “${cleanTag}” shelf to ${count} ${count === 1 ? 'book' : 'books'}.`
          : `Removed “${cleanTag}” shelf from ${count} ${count === 1 ? 'book' : 'books'}.`
      );
    } catch (e: unknown) {
      // The picker clears "Another shelf" before asking; a refusal gives the name back.
      if (busyKey === '__custom__') customTag = cleanTag;
      error =
        e instanceof Error && e.message ? e.message : 'Couldn’t update shelves on the chosen books.';
    } finally {
      busyTag = '';
    }
  }

  function handleDone() {
    if (busyTag) return;
    closedViaDone = true;
    open = false;
  }

  function handleDialogClose() {
    const changed = didChange;
    const viaDone = closedViaDone;
    didChange = false;
    closedViaDone = false;
    if (viaDone) {
      onDone?.(changed);
    } else {
      onCancel?.();
    }
  }
</script>

<Dialog
  bind:open
  title="Shelves"
  subtitle={formatBulkSheetTitle(slugs.length)}
  dismissible={!busyTag}
  onclose={handleDialogClose}
>
  <div class="bs-body" bind:this={bodyEl}>
    <p class="bs-hint">
      Switches apply right away. A shelf is on only when every chosen book is on it.
    </p>
    <ShelfPicker
      selectedTags={coverage.allOnTags}
      allTags={coverage.choices}
      tagHints={coverage.hints}
      bind:customTag
      {busyTag}
      {error}
      onToggleTag={(tag, enabled) => void applyTag(tag, enabled, tag)}
      onAddTag={(tag) => void applyTag(tag, true, '__custom__')}
    />
  </div>

  {#snippet footer()}
    <Button variant="primary" disabled={Boolean(busyTag)} onclick={handleDone}>Done</Button>
  {/snippet}
</Dialog>

<style>
  .bs-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .bs-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }
</style>
