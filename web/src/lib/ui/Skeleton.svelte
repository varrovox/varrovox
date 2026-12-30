<script lang="ts">
  interface Props {
    variant?: 'cover' | 'line';
    width?: 'full' | 'title' | 'short';
    size?: 'sm' | 'md';
  }

  let { variant = 'line', width = 'full', size = 'md' }: Props = $props();
</script>

<span
  class={[
    'vv-skeleton',
    variant === 'cover' ? 'vv-skeleton-cover' : ['vv-skeleton-line', `vv-skeleton-${size}`, `vv-skeleton-w-${width}`],
  ]}
  aria-hidden="true"
></span>

<style>
  .vv-skeleton {
    display: block;
    background: var(--color-surface-subtle);
    border-radius: var(--radius-sm);
    animation: vv-skeleton-pulse 1.6s ease-in-out infinite;
  }

  .vv-skeleton-cover {
    width: 100%;
    aspect-ratio: 2 / 3;
    border: var(--border-hairline) solid var(--color-line);
  }

  .vv-skeleton-line {
    height: var(--text-sm);
  }

  .vv-skeleton-sm {
    height: var(--text-xs);
  }

  .vv-skeleton-md {
    height: var(--text-sm);
  }

  .vv-skeleton-w-full {
    width: 100%;
  }

  .vv-skeleton-w-title {
    width: 82%;
  }

  .vv-skeleton-w-short {
    width: 54%;
  }

  @keyframes vv-skeleton-pulse {
    0%,
    100% {
      opacity: 1;
    }
    50% {
      opacity: var(--opacity-disabled);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-skeleton {
      animation: none;
    }
  }
</style>
