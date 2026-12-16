<script lang="ts">
  import { api, type BookSummary } from '../../lib/api';
  import { buildBulkTagsBody, computeBulkShelfCoverage } from '../../lib/bulk';
  import { Button } from '../../lib/ui';
  import ShelfPicker from '../../components/ShelfPicker.svelte';
  import BulkDialogFrame from './BulkDialogFrame.svelte';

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
  let frameRef = $state<BulkDialogFrame | null>(null);
  // Session-level coverage overrides so switches update immediately on success even while
  // the background library refresh is in flight (reset whenever the dialog reopens).
  let tagOverrides = $state<Record<string, 'all' | 'none'>>({});

  let didChange = false;
  let closedViaDone = false;

  function resetForm() {
    customTag = '';
    busyTag = '';
    error = '';
    tagOverrides = {};
    didChange = false;
    closedViaDone = false;
  }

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
      await frameRef?.focusInvalid('input');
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

<BulkDialogFrame
  bind:this={frameRef}
  bind:open
  title="Shelves"
  count={slugs.length}
  busy={Boolean(busyTag)}
  onOpenReset={resetForm}
  onClose={handleDialogClose}
>
  <p class="bd-hint">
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

  {#snippet footer()}
    <Button variant="primary" disabled={Boolean(busyTag)} onclick={handleDone}>Done</Button>
  {/snippet}
</BulkDialogFrame>
