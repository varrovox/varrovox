<script module lang="ts">
  export interface ToastItem {
    id: number;
    msg: string;
    isErr: boolean;
  }
</script>

<script lang="ts">
  interface Props {
    items: readonly ToastItem[];
    hasTabBar?: boolean;
  }

  let { items, hasTabBar = false }: Props = $props();
  let stackEl = $state<HTMLDivElement | null>(null);

  $effect(() => {
    const el = stackEl;
    const count = items.length;
    // Read item ids so adding or replacing a toast re-promotes the stack above any open <dialog>.
    const _sig = items.map((item) => item.id).join(',');
    void _sig;
    if (!el || typeof el.showPopover !== 'function') return;
    if (count > 0) {
      try {
        if (el.matches(':popover-open')) {
          el.hidePopover();
        }
        el.showPopover();
      } catch {}
    } else {
      try {
        if (el.matches(':popover-open')) {
          el.hidePopover();
        }
      } catch {}
    }
  });
</script>

<div
  bind:this={stackEl}
  popover="manual"
  class={['qs-toast-stack', { 'qs-toast-above-tabs': hasTabBar }]}
>
  {#each items as item (item.id)}
    <div
      class={['qs-toast', { 'qs-toast-error': item.isErr }]}
      role={item.isErr ? 'alert' : 'status'}
    >
      {item.msg}
    </div>
  {/each}
</div>

<style>
  .qs-toast-stack {
    position: fixed;
    top: auto;
    left: var(--space-4);
    right: var(--space-4);
    bottom: var(--vv-toast-bottom, calc(var(--space-4) + var(--safe-bottom)));
    z-index: var(--z-toast);
    margin: 0;
    padding: 0;
    border: 0;
    background: transparent;
    color: inherit;
    overflow: visible;
    width: auto;
    height: auto;
    max-width: none;
    max-height: none;
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: var(--space-2);
    pointer-events: none;
  }

  .qs-toast-stack:empty {
    display: none;
  }

  .qs-toast-stack::backdrop {
    display: none;
  }

  .qs-toast-above-tabs {
    bottom: var(--vv-toast-bottom, calc(var(--tabbar-height) + var(--space-3) + var(--safe-bottom)));
  }

  :global(html.qs:has(.reader-shell)) .qs-toast-stack {
    bottom: calc(var(--tap-min) * 2 + var(--space-8) + var(--safe-bottom));
  }

  :global(html.qs:has(.reader-shell.chrome-hidden)) .qs-toast-stack {
    bottom: calc(var(--reader-status-height) + var(--space-4) + var(--safe-bottom));
  }

  :global(html.qs:has(.reader-shell .sel-bar:not(.sel-bar-top))) .qs-toast-stack {
    bottom: calc(var(--tap-min) * 3 + var(--space-14) + var(--safe-bottom));
  }

  :global(html.qs:has(.reader-shell.chrome-hidden .sel-bar:not(.sel-bar-top))) .qs-toast-stack {
    bottom: calc(var(--reader-status-height) + var(--tap-min) * 2 + var(--space-10) + var(--safe-bottom));
  }

  :global(html.qs:has(.player-layout)) .qs-toast-stack {
    top: calc(var(--topbar-height) + var(--border-hairline) + var(--space-3) + var(--safe-top));
    bottom: auto;
  }

  .qs-toast {
    padding: var(--space-3) var(--space-4);
    border-radius: var(--radius-md);
    background: var(--color-surface);
    border: var(--border-hairline) solid var(--color-line-strong);
    box-shadow: var(--shadow-overlay);
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    text-align: center;
    pointer-events: auto;
  }

  .qs-toast-error {
    border-color: var(--color-danger-line);
    color: var(--color-danger);
  }

  @media (min-width: 640px) {
    .qs-toast-stack {
      left: auto;
      right: calc(var(--space-5) + env(safe-area-inset-right, 0px));
      align-items: flex-end;
    }

    .qs-toast {
      max-width: var(--sidebar-width);
      text-align: left;
    }
  }

  @media (min-width: 960px) {
    .qs-toast-stack,
    .qs-toast-above-tabs {
      bottom: var(--vv-toast-bottom, calc(var(--space-5) + var(--safe-bottom)));
    }

    :global(html.qs:has(.reader-shell)) .qs-toast-stack {
      bottom: calc(var(--tap-min) + var(--space-8) + var(--safe-bottom));
    }

    :global(html.qs:has(.reader-shell .sel-bar:not(.sel-bar-top))) .qs-toast-stack {
      bottom: calc(var(--tap-min) * 2 + var(--space-14) + var(--safe-bottom));
    }

    :global(html.qs:has(.player-layout)) .qs-toast-stack {
      top: auto;
      bottom: calc(var(--space-5) + var(--safe-bottom));
    }
  }
</style>
