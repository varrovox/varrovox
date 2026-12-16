<script module lang="ts">
  interface DialogInstance {
    el: () => HTMLDialogElement | null;
    getOpener: () => { el: HTMLElement | null; focusVisible: boolean };
    setOpener: (el: HTMLElement | null, focusVisible: boolean) => void;
  }

  const openInstances: DialogInstance[] = [];
  let cancelBurstActive = false;
  let recentClosingOpener: {
    fromEl: HTMLDialogElement;
    el: HTMLElement | null;
    focusVisible: boolean;
  } | null = null;
</script>

<script lang="ts">
  import { onDestroy, type Snippet } from 'svelte';
  import { pushBackLayer } from '../backStack';
  import { focusRespectingModality } from '../focus';
  import IconButton from './IconButton.svelte';

  interface Props {
    open?: boolean;
    title: string;
    subtitle?: string;
    closeLabel?: string;
    /** From 640px up: centered modal or full-height side sheet. Phones always use a bottom sheet. */
    placement?: 'center' | 'start' | 'end';
    width?: 'default' | 'wide';
    /** Transparent backdrop still closes on outside tap and caps phone height at 45dvh. */
    scrim?: 'dim' | 'none';
    busy?: boolean;
    /** Set false when caller owns the backStack layer. */
    manageBackLayer?: boolean;
    onclose?: () => void;
    headerAction?: Snippet;
    children: Snippet;
    footer?: Snippet;
  }

  let {
    open = $bindable(false),
    title,
    subtitle,
    closeLabel = 'Close',
    placement = 'center',
    width = 'default',
    scrim = 'dim',
    busy = false,
    manageBackLayer = true,
    onclose,
    headerAction,
    children,
    footer,
  }: Props = $props();

  let canDismiss = $derived(!busy);
  let backTick = $state(0);

  const uid = $props.id();
  const titleId = `${uid}-title`;
  const subtitleId = `${uid}-subtitle`;

  let dialogEl = $state<HTMLDialogElement | null>(null);
  let titleEl = $state<HTMLHeadingElement | null>(null);

  export function focusTitle() {
    (titleEl ?? dialogEl)?.focus({ preventScroll: true });
  }
  let openerEl: HTMLElement | null = null;
  let openerWasFocusVisible = false;
  let wasOpen = false;
  let destroyed = false;
  let backdropPressStarted = false;
  let suppressNextNativeClose = false;

  const instance: DialogInstance = {
    el: () => dialogEl,
    getOpener: () => ({ el: openerEl, focusVisible: openerWasFocusVisible }),
    setOpener: (el, focusVisible) => {
      openerEl = el;
      openerWasFocusVisible = focusVisible;
    },
  };

  function removeInstance() {
    const idx = openInstances.indexOf(instance);
    if (idx >= 0) openInstances.splice(idx, 1);
  }

  function transferOpenerToStackedChildren(el: HTMLDialogElement | null): boolean {
    if (!el) return false;
    let transferred = false;
    for (const other of openInstances) {
      const otherOpener = other.getOpener().el;
      if (otherOpener && el.contains(otherOpener)) {
        other.setOpener(openerEl, openerWasFocusVisible);
        transferred = true;
      }
    }
    return transferred;
  }

  function restackAbove() {
    const idx = openInstances.indexOf(instance);
    if (idx < 0 || idx === openInstances.length - 1) return false;
    const prevFocused = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    for (let i = idx + 1; i < openInstances.length; i++) {
      const aboveEl = openInstances[i].el();
      if (aboveEl?.open) {
        aboveEl.close();
        aboveEl.showModal();
      }
    }
    const topEl = openInstances[openInstances.length - 1].el();
    if (topEl) {
      if (prevFocused && topEl.contains(prevFocused)) {
        prevFocused.focus();
      } else if (!topEl.contains(document.activeElement)) {
        topEl.focus();
      }
    }
    return true;
  }

  function restoreFocus() {
    const target = openerEl;
    const hadFocusVisible = openerWasFocusVisible;
    openerEl = null;
    openerWasFocusVisible = false;
    // If another modal dialog is still open (e.g. closing a handoff source or closing
    // a stacked dialog), keep focus inside that topmost open dialog when the opener is gone
    // or sits outside it instead of dropping focus to document.body.
    const topEl = openInstances.length > 0 ? openInstances[openInstances.length - 1].el() : null;
    if (!target || !target.isConnected) {
      if (topEl && !topEl.contains(document.activeElement)) {
        topEl.focus();
      }
      return;
    }
    if (topEl && !topEl.contains(target)) {
      if (!topEl.contains(document.activeElement)) {
        topEl.focus();
      }
      return;
    }
    focusRespectingModality(target, hadFocusVisible);
  }

  function requestClose() {
    if (!open || !canDismiss) return;
    open = false;
  }

  $effect(() => {
    void backTick;
    if (!open || !manageBackLayer) return;
    const release = pushBackLayer(() => {
      if (!canDismiss) {
        backTick++;
        return;
      }
      open = false;
    });
    // Release after the current flush. When this dialog hands off to another one in the same
    // flush (Manage → Activity), the successor pushes its layer first, so release leaves this
    // entry orphaned for backStack to skip instead of queueing a history.back() that would
    // pop the successor and close it the moment it opens.
    return () => queueMicrotask(() => release());
  });

  $effect(() => {
    const el = dialogEl;
    if (!el) return;

    if (open && !el.open) {
      if (recentClosingOpener) {
        openerEl = recentClosingOpener.el;
        openerWasFocusVisible = recentClosingOpener.focusVisible;
        recentClosingOpener = null;
      } else {
        openerEl = document.activeElement instanceof HTMLElement ? document.activeElement : null;
        openerWasFocusVisible = Boolean(openerEl?.matches?.(':focus-visible'));
      }
      wasOpen = true;
      backdropPressStarted = false;
      removeInstance();
      openInstances.push(instance);
      el.showModal();
      if (!el.querySelector('[autofocus]')) {
        el.focus();
      }
    } else if (!open && el.open) {
      removeInstance();
      // If another dialog opened from inside this one in the same flush, transfer our
      // pre-dialog opener so closing the destination returns focus to the real trigger.
      const transferred = transferOpenerToStackedChildren(el);
      if (!transferred) {
        recentClosingOpener = {
          fromEl: el,
          el: openerEl,
          focusVisible: openerWasFocusVisible,
        };
      }
      el.close();
    }
  });

  function handleNativeClose() {
    // Ignore a stale queued close event if the dialog was reopened in the meantime.
    if (dialogEl?.open) return;
    backdropPressStarted = false;
    // If Chromium's CloseWatcher grouped stacked dialogs and natively closed a non-topmost
    // dialog on the same Escape press (cancelable=false), keep it open.
    const isNonTopmost =
      openInstances.length > 0 && openInstances[openInstances.length - 1] !== instance;
    if ((suppressNextNativeClose || isNonTopmost) && open && !destroyed && dialogEl) {
      suppressNextNativeClose = false;
      try {
        dialogEl.showModal();
        const hadAbove = restackAbove();
        if (!hadAbove && !dialogEl.contains(document.activeElement)) {
          dialogEl.focus();
        }
        return;
      } catch {}
    }
    suppressNextNativeClose = false;
    // Browsers allow a second consecutive Escape to bypass cancel; keep modal open while locked.
    if (!canDismiss && open && !destroyed && dialogEl) {
      try {
        removeInstance();
        openInstances.push(instance);
        dialogEl.showModal();
        return;
      } catch {}
    }
    removeInstance();
    transferOpenerToStackedChildren(dialogEl);
    if (recentClosingOpener && recentClosingOpener.fromEl === dialogEl) {
      recentClosingOpener = null;
    }
    if (open) {
      open = false;
    }
    if (wasOpen) {
      wasOpen = false;
      restoreFocus();
      onclose?.();
    }
  }

  function handleCancel(e: Event) {
    e.preventDefault();
    // Only one Dialog closes per Escape press. Chromium's CloseWatcher can group stacked
    // dialogs opened without intervening user activation and dispatch cancel across all of
    // them (with microtasks flushing between watchers in the same key event).
    const isTopmost =
      openInstances.length === 0 || openInstances[openInstances.length - 1] === instance;
    if (!isTopmost || cancelBurstActive) {
      suppressNextNativeClose = true;
      return;
    }
    cancelBurstActive = true;
    setTimeout(() => {
      cancelBurstActive = false;
    }, 0);
    requestClose();
  }

  function handlePointerDown(e: PointerEvent) {
    backdropPressStarted = e.target === dialogEl;
  }

  function handleMouseDown(e: MouseEvent) {
    // Fallback for synthetic mousedown events when pointerdown is not dispatched.
    backdropPressStarted = e.target === dialogEl;
  }

  function handleBackdropClick(e: MouseEvent) {
    const startedOnBackdrop = backdropPressStarted;
    backdropPressStarted = false;
    if (startedOnBackdrop && e.target === dialogEl) {
      requestClose();
    }
  }

  onDestroy(() => {
    destroyed = true;
    removeInstance();
    transferOpenerToStackedChildren(dialogEl);
    if (recentClosingOpener && recentClosingOpener.fromEl === dialogEl) {
      recentClosingOpener = null;
    }
    if (dialogEl?.open) {
      dialogEl.close();
    }
    if (wasOpen) {
      wasOpen = false;
      restoreFocus();
    }
  });
</script>

<dialog
  bind:this={dialogEl}
  class={[
    'vv-dialog',
    placement === 'start' && 'vv-dialog-start',
    placement === 'end' && 'vv-dialog-end',
    width === 'wide' && 'vv-dialog-wide',
    scrim === 'none' && 'vv-dialog-scrim-none',
  ]}
  tabindex="-1"
  aria-labelledby={titleId}
  aria-describedby={subtitle ? subtitleId : undefined}
  onclose={handleNativeClose}
  oncancel={handleCancel}
  onpointerdown={handlePointerDown}
  onmousedown={handleMouseDown}
  onclick={handleBackdropClick}
>
  <header class="vv-dialog-head">
    <div class="vv-dialog-head-text">
      <h2 bind:this={titleEl} id={titleId} class="vv-dialog-title" tabindex="-1">{title}</h2>
      {#if subtitle}
        <p id={subtitleId} class="vv-dialog-sub">{subtitle}</p>
      {/if}
    </div>
    <div class="vv-dialog-head-actions">
      {#if headerAction}
        {@render headerAction()}
      {/if}
      <IconButton
        icon="x"
        label={closeLabel}
        variant="ghost"
        disabled={!canDismiss}
        onclick={requestClose}
      />
    </div>
  </header>

  <div class="vv-dialog-body">
    {@render children()}
  </div>

  {#if footer}
    <footer class="vv-dialog-foot">
      {@render footer()}
    </footer>
  {/if}
</dialog>

<style>
  .vv-dialog {
    --icon-cutout: var(--color-surface);
    width: 100%;
    max-width: 100vw;
    max-height: var(--dialog-max-h);
    margin: auto auto 0 auto;
    padding: 0;
    border: var(--border-hairline) solid var(--color-line);
    border-bottom: 0;
    border-radius: var(--radius-lg) var(--radius-lg) 0 0;
    background: var(--color-surface);
    color: var(--color-ink);
    box-shadow: var(--shadow-overlay);
    overflow: hidden;
  }

  .vv-dialog[open] {
    display: flex;
    flex-direction: column;
  }

  .vv-dialog:focus {
    outline: none;
  }

  .vv-dialog::backdrop {
    background: var(--color-scrim);
  }

  .vv-dialog-scrim-none {
    max-height: var(--dialog-peek-max-h);
  }

  .vv-dialog-scrim-none::backdrop {
    background: transparent;
  }

  .vv-dialog-head {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    padding: var(--space-3) var(--space-4) var(--space-3) var(--space-5);
    border-bottom: var(--border-hairline) solid var(--color-line);
    background: var(--color-surface);
  }

  .vv-dialog-head-text {
    min-width: 0;
  }

  .vv-dialog-head-actions {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    gap: var(--space-1);
  }

  .vv-dialog-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .vv-dialog-title:focus {
    outline: none;
  }

  .vv-dialog-sub {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .vv-dialog-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: var(--space-4) var(--space-5) calc(var(--space-5) + env(safe-area-inset-bottom, 0px));
  }

  .vv-dialog-body:has(+ .vv-dialog-foot) {
    padding-bottom: var(--space-5);
  }

  .vv-dialog-foot {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: var(--space-2);
    padding: var(--space-3) var(--space-5) calc(var(--space-3) + env(safe-area-inset-bottom, 0px));
    border-top: var(--border-hairline) solid var(--color-line);
    background: var(--color-surface);
  }

  :global(html.ios-standalone-clipped) .vv-dialog-body {
    padding-bottom: var(--space-5);
  }

  :global(html.ios-standalone-clipped) .vv-dialog-foot {
    padding-bottom: var(--space-3);
  }

  @media (min-width: 640px) {
    .vv-dialog {
      width: min(var(--dialog-max-w), calc(100vw - var(--space-8)));
      max-height: var(--dialog-max-h);
      margin: auto;
      border-bottom: var(--border-hairline) solid var(--color-line);
      border-radius: var(--radius-lg);
    }

    .vv-dialog-body {
      padding-bottom: var(--space-5);
    }

    .vv-dialog-foot {
      padding-bottom: var(--space-3);
    }

    .vv-dialog-start,
    .vv-dialog-end {
      width: min(var(--dialog-side-w), calc(100vw - var(--space-8)));
      height: 100dvh;
      max-height: 100dvh;
      border-top: 0;
      border-bottom: 0;
      border-radius: 0;
    }

    .vv-dialog-wide.vv-dialog-start,
    .vv-dialog-wide.vv-dialog-end {
      width: min(var(--dialog-side-w-wide), calc(100vw - var(--space-8)));
    }

    .vv-dialog-start {
      margin: 0 auto 0 0;
      border-left: 0;
      border-right: var(--border-hairline) solid var(--color-line);
    }

    .vv-dialog-end {
      margin: 0 0 0 auto;
      border-right: 0;
      border-left: var(--border-hairline) solid var(--color-line);
    }

    .vv-dialog-start .vv-dialog-head,
    .vv-dialog-end .vv-dialog-head {
      padding-top: calc(var(--space-3) + env(safe-area-inset-top, 0px));
    }

    :global(html.ios-standalone) .vv-dialog-start .vv-dialog-head,
    :global(html.ios-standalone) .vv-dialog-end .vv-dialog-head {
      padding-top: calc(var(--space-8) + env(safe-area-inset-top, 0px));
    }

    .vv-dialog-start .vv-dialog-body,
    .vv-dialog-end .vv-dialog-body {
      padding-bottom: calc(var(--space-5) + env(safe-area-inset-bottom, 0px));
    }

    .vv-dialog-start .vv-dialog-foot,
    .vv-dialog-end .vv-dialog-foot {
      padding-bottom: calc(var(--space-3) + env(safe-area-inset-bottom, 0px));
    }

    :global(html.ios-standalone-clipped) .vv-dialog-start .vv-dialog-body,
    :global(html.ios-standalone-clipped) .vv-dialog-end .vv-dialog-body {
      padding-bottom: var(--space-5);
    }

    :global(html.ios-standalone-clipped) .vv-dialog-start .vv-dialog-foot,
    :global(html.ios-standalone-clipped) .vv-dialog-end .vv-dialog-foot {
      padding-bottom: var(--space-3);
    }
  }
</style>
