<script lang="ts">
  interface Props {
    value: number;
    label: string;
    /** 'narrator' (amber) for reading/listening position only; 'neutral' for storage, uploads, downloads, and jobs. */
    tone?: 'narrator' | 'neutral';
    indeterminate?: boolean;
  }

  let { value, label, tone = 'narrator', indeterminate = false }: Props = $props();

  let clamped = $derived(Math.max(0, Math.min(100, Math.round(Number.isFinite(value) ? value : 0))));
</script>

<div
  class={[
    'vv-progress',
    `vv-progress-${tone}`,
    { 'vv-progress-indeterminate': indeterminate },
  ]}
  role="progressbar"
  aria-label={label}
  aria-valuenow={indeterminate ? undefined : clamped}
  aria-valuemin={0}
  aria-valuemax={100}
>
  <div class="vv-progress-fill" style:width={indeterminate ? undefined : `${clamped}%`}></div>
</div>

<style>
  .vv-progress {
    width: 100%;
    height: var(--bar-height);
    border-radius: var(--radius-sm);
    background: var(--color-narrator-track);
    overflow: hidden;
  }

  .vv-progress-neutral {
    background: var(--color-line);
  }

  .vv-progress-fill {
    height: 100%;
    border-radius: var(--radius-sm);
    background: var(--color-narrator);
    transition: width var(--duration-ui) var(--ease-out);
  }

  .vv-progress-neutral .vv-progress-fill {
    background: var(--color-ink);
  }

  .vv-progress-indeterminate .vv-progress-fill {
    width: 38%;
    animation: vv-progress-slide 1.5s var(--ease-out) infinite;
  }

  @keyframes vv-progress-slide {
    0% {
      transform: translateX(-100%);
    }
    100% {
      transform: translateX(300%);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-progress-fill {
      transition-duration: 0.01ms;
    }

    .vv-progress-indeterminate .vv-progress-fill {
      animation: none;
      width: 50%;
      transform: none;
      opacity: var(--opacity-press);
    }
  }
</style>
