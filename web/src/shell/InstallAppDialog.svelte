<script lang="ts">
  import { Button, Dialog } from '../lib/ui';

  interface Props {
    open?: boolean;
    canNativeInstall?: boolean;
    onNativeInstall: () => Promise<void>;
  }

  let {
    open = $bindable(false),
    canNativeInstall = false,
    onNativeInstall,
  }: Props = $props();

  const ua = typeof navigator !== 'undefined' ? navigator.userAgent : '';
  const isIOS =
    /iPad|iPhone|iPod/.test(ua) ||
    (typeof navigator !== 'undefined' &&
      navigator.platform === 'MacIntel' &&
      navigator.maxTouchPoints > 1);
  const isBraveIOS = isIOS && /Brave|FxiOS|CriOS|EdgiOS/.test(ua);
  const isSafariIOS = isIOS && !isBraveIOS;
  const host = typeof window !== 'undefined' ? window.location.host : '';

  let installing = $state(false);

  async function doInstall() {
    if (installing) return;
    installing = true;
    try {
      await onNativeInstall();
      open = false;
    } finally {
      installing = false;
    }
  }
</script>

{#snippet installFooter()}
  <Button variant="primary" icon="install" busy={installing} onclick={() => void doInstall()}>
    {installing ? 'Installing…' : 'Install'}
  </Button>
{/snippet}

<Dialog
  bind:open
  title="Install app"
  subtitle="Full screen, with lock-screen audio controls"
  placement="center"
  footer={canNativeInstall ? installFooter : undefined}
>
  <div class="install-lead">
    <img src="/icon-192.png" alt="Varrovox app icon" class="install-icon" width="48" height="48" />
    {#if canNativeInstall}
      <p class="install-copy">
        Install Varrovox to your home screen or desktop for a dedicated reading and listening
        window.
      </p>
    {:else}
      <p class="install-copy">
        Add Varrovox to your Home Screen for full-screen reading and lock-screen playback controls.
      </p>
    {/if}
  </div>

  {#if !canNativeInstall}
    {#if isIOS}
      <ol class="install-steps">
        <li>Tap the <strong>Share</strong> button in Safari’s toolbar.</li>
        <li>Scroll down and tap <strong>Add to Home Screen</strong>.</li>
        <li>Tap <strong>Add</strong>, then open Varrovox from your Home Screen.</li>
      </ol>

      {#if !isSafariIOS}
        <p class="install-note">
          Using another browser on iPhone? If Add to Home Screen is missing from the Share menu,
          open <span class="install-host">{host}</span> in Safari.
        </p>
      {/if}

      <p class="install-note">
        Home Screen apps keep their own sign-in. You’ll sign in once after opening it, and it stays
        signed in for 30 days.
      </p>
    {:else}
      <ol class="install-steps">
        <li>Open the browser menu.</li>
        <li>Choose <strong>Install app</strong> or <strong>Add to Home Screen</strong>.</li>
      </ol>
    {/if}
  {/if}
</Dialog>

<style>
  .install-lead {
    display: flex;
    align-items: center;
    gap: var(--space-4);
  }

  .install-icon {
    width: var(--space-12);
    height: var(--space-12);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line-cover);
    flex-shrink: 0;
    display: block;
  }

  .install-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
    max-width: var(--prose-max);
  }

  .install-steps {
    margin: var(--space-5) 0 0;
    padding: var(--space-4) 0 0 var(--space-5);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
  }

  .install-steps strong {
    font-weight: var(--weight-semibold);
  }

  .install-note {
    margin: var(--space-3) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .install-host {
    font-family: var(--font-mono);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }
</style>
