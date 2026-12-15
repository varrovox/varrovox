<script lang="ts">
  import type { AudioPreviewController } from '../../lib/audioPreview.svelte';
  import { Button } from '../../lib/ui';

  interface Props {
    token?: string;
    meta?: string;
    metaMono?: boolean;
    phonemes?: string;
    context?: string;
    listenKey: string;
    listenLabel?: string;
    preview: AudioPreviewController;
    actionLabel?: string;
    actionVariant?: 'secondary' | 'ghost';
    onListen?: () => void;
    onAction?: () => void;
  }

  let {
    token = '',
    meta = '',
    metaMono = false,
    phonemes = '',
    context = '',
    listenKey,
    listenLabel = 'Listen',
    preview,
    actionLabel = '',
    actionVariant = 'secondary',
    onListen,
    onAction,
  }: Props = $props();

  let isLoading = $derived(preview.isLoading(listenKey));
  let isPlaying = $derived(preview.isPlaying(listenKey));
  let errorText = $derived(preview.errorFor(listenKey));
  let spokenTarget = $derived(token || meta || 'this item');

  function handleListenClick() {
    if (isPlaying) {
      preview.stop();
      return;
    }
    onListen?.();
  }
</script>

<div class="sr-row">
  <div class="sr-body">
    {#if token || meta}
      <div class="sr-head">
        {#if token}
          <span class="sr-token">{token}</span>
        {/if}
        {#if meta}
          <span class={['sr-meta', { 'sr-meta-mono': metaMono }]}>{meta}</span>
        {/if}
      </div>
    {/if}

    {#if phonemes}
      <p class="sr-phonemes" dir="ltr">{phonemes}</p>
    {/if}

    {#if context}
      <p class="sr-context">{context}</p>
    {/if}

    {#if isPlaying}
      <p class="sr-playing" role="status">Playing</p>
    {/if}

    {#if errorText}
      <p class="sr-error" role="alert">{errorText}</p>
    {/if}
  </div>

  {#if onListen || (actionLabel && onAction)}
    <div class="sr-actions">
      {#if onListen}
        <Button
          variant="ghost"
          busy={isLoading}
          ariaLabel={isPlaying ? `Stop ${spokenTarget}` : `${listenLabel} to ${spokenTarget}`}
          onclick={handleListenClick}
        >
          {isLoading ? 'Preparing…' : isPlaying ? 'Stop' : listenLabel}
        </Button>
      {/if}
      {#if actionLabel && onAction}
        <Button variant={actionVariant} onclick={onAction}>
          {actionLabel}
        </Button>
      {/if}
    </div>
  {/if}
</div>

<style>
  .sr-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .sr-row:last-child {
    border-bottom: 0;
  }

  .sr-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
    flex: 1 1 auto;
  }

  .sr-head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-1) var(--space-3);
    min-width: 0;
  }

  .sr-token {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .sr-meta {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
    overflow-wrap: anywhere;
  }

  .sr-meta-mono {
    font-family: var(--font-mono);
  }

  .sr-phonemes {
    margin: 0;
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    user-select: text;
    -webkit-user-select: text;
    white-space: normal;
    overflow-wrap: anywhere;
  }

  .sr-context {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .sr-playing {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .sr-error {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .sr-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    margin-left: calc(var(--space-3) * -1);
  }

  @media (min-width: 640px) {
    .sr-row {
      flex-direction: row;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--space-4);
    }

    .sr-actions {
      flex-shrink: 0;
      margin-left: 0;
    }
  }
</style>
