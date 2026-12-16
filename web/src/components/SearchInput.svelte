<script lang="ts">
  import { tick } from 'svelte';
  import { Field, IconButton } from '../lib/ui';

  interface Props {
    label: string;
    placeholder?: string;
    value?: string;
    clearLabel?: string;
    focusOnClear?: boolean;
  }

  let {
    label,
    placeholder,
    value = $bindable(''),
    clearLabel = 'Clear search',
    focusOnClear = true,
  }: Props = $props();

  let wrapEl = $state<HTMLDivElement | null>(null);

  export function getInput(): HTMLInputElement | null {
    return wrapEl?.querySelector<HTMLInputElement>('input') ?? null;
  }

  export function focus(opts?: FocusOptions) {
    getInput()?.focus(opts);
  }

  export function blur() {
    getInput()?.blur();
  }

  async function handleClear() {
    value = '';
    if (focusOnClear) {
      await tick();
      focus({ preventScroll: true });
    }
  }
</script>

<div class={['vv-search', { 'vv-search-has-value': Boolean(value) }]} bind:this={wrapEl}>
  <Field
    {label}
    hideLabel
    type="search"
    inputmode="search"
    enterkeyhint="search"
    leadingIcon="search"
    placeholder={placeholder ?? label}
    bind:value
  />
  {#if value}
    <span class="vv-search-clear">
      <IconButton icon="x" label={clearLabel} variant="ghost" onclick={() => void handleClear()} />
    </span>
  {/if}
</div>

<style>
  .vv-search {
    position: relative;
    flex: 1;
    min-width: 0;
  }

  .vv-search-clear {
    position: absolute;
    top: 0;
    right: 0;
    display: inline-flex;
  }

  .vv-search :global(.vv-control:focus-visible) {
    border-color: var(--color-line);
  }

  .vv-search-has-value :global(.vv-control) {
    padding-right: var(--space-10);
  }
</style>
