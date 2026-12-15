<script module lang="ts">
  let mountedSaveBars = 0;
</script>

<script lang="ts">
  import { Button } from '../lib/ui';

  interface Props {
    ariaLabel?: string;
    label: string;
    error?: string;
    secondaryLabel?: string;
    primaryLabel?: string;
    primaryBusy?: boolean;
    primaryDisabled?: boolean;
    secondaryDisabled?: boolean;
    onSecondary: () => void;
    onPrimary: () => void;
  }

  let {
    ariaLabel = 'Unsaved changes',
    label,
    error = '',
    secondaryLabel = 'Discard',
    primaryLabel = 'Save',
    primaryBusy = false,
    primaryDisabled = false,
    secondaryDisabled = false,
    onSecondary,
    onPrimary,
  }: Props = $props();

  $effect(() => {
    mountedSaveBars++;
    if (typeof document !== 'undefined') {
      document.documentElement.classList.add('has-save-bar');
    }
    return () => {
      mountedSaveBars = Math.max(0, mountedSaveBars - 1);
      if (mountedSaveBars === 0 && typeof document !== 'undefined') {
        document.documentElement.classList.remove('has-save-bar');
      }
    };
  });
</script>

<div class="sb-bar" role="region" aria-label={ariaLabel}>
  <div class="sb-inner">
    <div class="sb-col">
      {#if error}
        <p class="sb-error" role="alert">{error}</p>
      {/if}
      <div class="sb-row">
        <span class="sb-label">{label}</span>
        <div class="sb-actions">
          <Button
            variant="ghost"
            disabled={secondaryDisabled || primaryBusy}
            onclick={onSecondary}
          >
            {secondaryLabel}
          </Button>
          <Button
            variant="primary"
            busy={primaryBusy}
            disabled={primaryDisabled}
            onclick={onPrimary}
          >
            {primaryLabel}
          </Button>
        </div>
      </div>
    </div>
  </div>
</div>

<style>
  .sb-bar {
    position: fixed;
    left: 0;
    right: 0;
    bottom: calc(var(--tabbar-height) + var(--border-hairline) + env(safe-area-inset-bottom, 0px));
    z-index: var(--z-chrome);
    background: var(--color-surface);
    border-top: var(--border-hairline) solid var(--color-line-strong);
  }

  :global(html.ios-standalone-clipped) .sb-bar {
    bottom: calc(var(--tabbar-height) + var(--border-hairline));
  }

  .sb-inner {
    max-width: var(--container-max);
    margin: 0 auto;
    padding: var(--space-3) var(--space-4);
  }

  .sb-col {
    max-width: var(--prose-max);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .sb-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .sb-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2) var(--space-3);
  }

  .sb-label {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    font-variant-numeric: tabular-nums;
  }

  .sb-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    flex-shrink: 0;
  }

  :global(html.qs.has-save-bar .qs-toast-stack) {
    bottom: calc(var(--tabbar-height) + var(--space-14) + var(--space-6) + env(safe-area-inset-bottom, 0px));
    transition-property: none;
  }

  :global(html.ios-standalone-clipped.has-save-bar .qs-toast-stack) {
    bottom: calc(var(--tabbar-height) + var(--space-14) + var(--space-6));
  }

  @media (min-width: 640px) {
    .sb-inner {
      padding: var(--space-3) var(--space-6);
    }
  }

  @media (min-width: 960px) {
    .sb-bar {
      bottom: 0;
      padding-bottom: env(safe-area-inset-bottom, 0px);
    }

    :global(html.ios-standalone-clipped) .sb-bar {
      bottom: 0;
      padding-bottom: 0;
    }

    .sb-inner {
      padding: var(--space-3) var(--space-8);
    }

    :global(html.qs.has-save-bar .qs-toast-stack) {
      bottom: calc(var(--space-14) + var(--space-6) + env(safe-area-inset-bottom, 0px));
    }

    :global(html.ios-standalone-clipped.has-save-bar .qs-toast-stack) {
      bottom: calc(var(--space-14) + var(--space-6));
    }
  }
</style>
