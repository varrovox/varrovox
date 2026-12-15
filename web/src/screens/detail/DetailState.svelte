<script lang="ts">
  import { tick } from 'svelte';
  import { getRouteSignals } from '../../lib/routeSignals';
  import { Button, Icon, type IconName } from '../../lib/ui';

  interface Props {
    icon: IconName;
    title: string;
    message: string;
    backLabel: string;
    role?: 'alert';
    retrying?: boolean;
    onBack: () => void;
    onRetry?: () => void;
  }

  let {
    icon,
    title,
    message,
    backLabel,
    role,
    retrying = false,
    onBack,
    onRetry,
  }: Props = $props();

  const uid = $props.id();
  const titleId = `${uid}-title`;
  const routeSignals = getRouteSignals();
  let retryBtnRef = $state<Button | null>(null);

  $effect(() => {
    void tick().then(() => routeSignals?.reportReady());
  });

  export function focusRetry() {
    retryBtnRef?.focus({ preventScroll: true });
  }
</script>

<section class="detail-state" {role} aria-labelledby={titleId}>
  <span class="detail-state-icon" aria-hidden="true">
    <Icon name={icon} size="lg" />
  </span>
  <h1 id={titleId} tabindex="-1" class="detail-state-title">{title}</h1>
  <p class="detail-state-copy">{message}</p>
  <div class="detail-state-actions">
    {#if onRetry}
      <Button
        bind:this={retryBtnRef}
        variant="primary"
        icon="refresh"
        busy={retrying}
        onclick={onRetry}
      >
        {retrying ? 'Trying again…' : 'Try again'}
      </Button>
      <Button variant="ghost" icon="arrow-left" onclick={onBack}>{backLabel}</Button>
    {:else}
      <Button variant="secondary" icon="arrow-left" onclick={onBack}>{backLabel}</Button>
    {/if}
  </div>
</section>

<style>
  .detail-state {
    padding: var(--space-10) 0;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    max-width: var(--prose-max);
  }

  .detail-state-icon {
    color: var(--color-ink-tertiary);
    display: inline-flex;
  }

  .detail-state-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .detail-state-copy {
    margin: 0;
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .detail-state-actions {
    margin-top: var(--space-1);
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }
</style>
