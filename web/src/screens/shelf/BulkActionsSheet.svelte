<script lang="ts">
  import type { JobRow } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import { formatBulkSheetTitle } from '../../lib/bulk';
  import { Dialog, Icon, ListRow } from '../../lib/ui';

  export type BulkActionChoice =
    | 'series'
    | 'collection'
    | 'author'
    | 'genre'
    | 'shelves'
    | 'clear_series'
    | 'sync'
    | 'enrich';

  interface Props {
    open?: boolean;
    count: number;
    discoverEnabled: boolean;
    isOffline: boolean;
    activeEnrichJob?: JobRow | null;
    syncReadyCount?: number;
    syncQueueableCount?: number;
    onSelect: (action: BulkActionChoice) => void;
    onclose?: () => void;
  }

  let {
    open = $bindable(false),
    count,
    discoverEnabled,
    isOffline,
    activeEnrichJob = null,
    syncReadyCount = 0,
    syncQueueableCount = 0,
    onSelect,
    onclose,
  }: Props = $props();

  let title = $derived(formatBulkSheetTitle(count));
  let showSync = $derived(!isOffline && syncReadyCount > 0);
  let syncTitle = $derived(syncReadyCount === 1 ? 'Sync audiobook' : 'Sync audiobooks');
  let syncMeta = $derived.by(() => {
    if (syncQueueableCount === 0) return 'Already syncing';
    if (syncQueueableCount < count) {
      return syncQueueableCount === 1
        ? '1 ready to sync'
        : `${syncQueueableCount} ready to sync`;
    }
    return undefined;
  });
  let showEnrich = $derived(discoverEnabled && !isOffline);
  let enrichHeldMeta = $derived.by(() => {
    if (!activeEnrichJob) return undefined;
    if (activeEnrichJob.status === 'running' && activeEnrichJob.progress_pct > 0) {
      return `Another fill is running · ${Math.round(activeEnrichJob.progress_pct)}%`;
    }
    return 'Another fill is running';
  });

  // Back button closes this sheet. Mount BulkActionsSheet after its destination dialogs
  // so handing off to an action pushes the destination layer before this one releases.
  $effect(() => {
    if (!open) return;
    return pushBackLayer(() => (open = false));
  });

  function choose(action: BulkActionChoice) {
    open = false;
    onSelect(action);
  }
</script>

<Dialog bind:open {title} {onclose}>
  <div class="ba-rows">
    <ListRow title="Add to a series" onclick={() => choose('series')}>
      {#snippet leading()}<Icon name="series" size="md" />{/snippet}
    </ListRow>

    <ListRow title="Add to a collection" onclick={() => choose('collection')}>
      {#snippet leading()}<Icon name="collections" size="md" />{/snippet}
    </ListRow>

    <ListRow title="Change the author" onclick={() => choose('author')}>
      {#snippet leading()}<Icon name="authors" size="md" />{/snippet}
    </ListRow>

    <ListRow title="Change the genre" onclick={() => choose('genre')}>
      {#snippet leading()}<Icon name="list" size="md" />{/snippet}
    </ListRow>

    <ListRow title="Shelves" onclick={() => choose('shelves')}>
      {#snippet leading()}<Icon name="organize" size="md" />{/snippet}
    </ListRow>

    <ListRow title="Remove from series" onclick={() => choose('clear_series')}>
      {#snippet leading()}<Icon name="x" size="md" />{/snippet}
    </ListRow>

    {#if showSync}
      <ListRow
        title={syncTitle}
        meta={syncMeta}
        disabled={syncQueueableCount === 0}
        onclick={() => choose('sync')}
      >
        {#snippet leading()}<Icon name="refresh" size="md" />{/snippet}
      </ListRow>
    {/if}

    {#if showEnrich}
      <ListRow
        title="Fill missing covers and details"
        meta={enrichHeldMeta}
        disabled={Boolean(activeEnrichJob)}
        onclick={() => choose('enrich')}
      >
        {#snippet leading()}<Icon name="refresh" size="md" />{/snippet}
      </ListRow>
    {/if}
  </div>
</Dialog>

<style>
  .ba-rows {
    display: flex;
    flex-direction: column;
  }
</style>
