<script lang="ts">
  import { fmtClock } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import { SLEEP_TIMER_MINUTES, type SleepMode } from '../../lib/player';
  import { Button, Dialog, Icon, ListRow } from '../../lib/ui';

  interface Props {
    open?: boolean;
    mode: SleepMode;
    remainingSec: number;
    minutesOptions?: readonly number[];
    /** Show an "Add 5 minutes" action while a timed timer is active (used by EpubReader). */
    showExtend?: boolean;
    onOff: () => void;
    onMinutes: (mins: number) => void;
    onEndOfChapter: () => void;
    onExtend?: (mins: number) => void;
  }

  let {
    open = $bindable(false),
    mode,
    remainingSec,
    minutesOptions = SLEEP_TIMER_MINUTES,
    showExtend = false,
    onOff,
    onMinutes,
    onEndOfChapter,
    onExtend,
  }: Props = $props();

  let activeMinutes = $state<number | null>(null);

  $effect(() => {
    if (!open) return;
    return pushBackLayer(() => (open = false));
  });

  $effect(() => {
    if (mode !== 'timed') {
      activeMinutes = null;
    }
  });

  let subtitle = $derived(
    mode === 'timed'
      ? `${fmtClock(remainingSec)} remaining`
      : mode === 'chapter'
        ? 'Stops at end of chapter'
        : undefined
  );

  function chooseOff() {
    activeMinutes = null;
    open = false;
    onOff();
  }

  function chooseMinutes(mins: number) {
    activeMinutes = mins;
    open = false;
    onMinutes(mins);
  }

  function chooseEndOfChapter() {
    activeMinutes = null;
    open = false;
    onEndOfChapter();
  }

  function chooseExtend() {
    open = false;
    onExtend?.(5);
  }
</script>

<Dialog bind:open title="Sleep timer" {subtitle}>
  <div class="sleep-list" role="group" aria-label="Sleep timer options">
    <ListRow
      title="Off"
      onclick={chooseOff}
    >
      {#snippet trailing()}
        {#if mode === 'off'}
          <span class="sleep-check" aria-hidden="true"><Icon name="check" size="md" /></span>
        {/if}
      {/snippet}
    </ListRow>

    {#each minutesOptions as mins (mins)}
      {@const isCurrent = mode === 'timed' && activeMinutes === mins}
      <ListRow
        title={`${mins} minutes`}
        subtitle={isCurrent ? 'Tap again to restart' : undefined}
        onclick={() => chooseMinutes(mins)}
      >
        {#snippet trailing()}
          {#if isCurrent}
            <span class="sleep-check" aria-hidden="true"><Icon name="check" size="md" /></span>
          {/if}
        {/snippet}
      </ListRow>
    {/each}

    <ListRow
      title="End of chapter"
      onclick={chooseEndOfChapter}
    >
      {#snippet trailing()}
        {#if mode === 'chapter'}
          <span class="sleep-check" aria-hidden="true"><Icon name="check" size="md" /></span>
        {/if}
      {/snippet}
    </ListRow>
  </div>

  {#if showExtend && mode === 'timed' && onExtend}
    <div class="sleep-extend">
      <Button variant="secondary" fullWidth onclick={chooseExtend}>Add 5 minutes</Button>
    </div>
  {/if}
</Dialog>

<style>
  .sleep-list {
    display: flex;
    flex-direction: column;
  }

  .sleep-check {
    display: inline-flex;
    align-items: center;
    color: var(--color-ink);
  }

  .sleep-extend {
    margin-top: var(--space-4);
  }
</style>
