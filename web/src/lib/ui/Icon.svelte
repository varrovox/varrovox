<script lang="ts">
  import { ICON_SHAPES, type IconName } from './icons';

  interface Props {
    name: IconName;
    size?: 'sm' | 'md' | 'lg';
    label?: string;
  }

  let { name, size = 'md', label }: Props = $props();

  let shapes = $derived(ICON_SHAPES[name]);
</script>

<svg
  class={['vv-icon', `vv-icon-${size}`]}
  viewBox="0 0 24 24"
  fill="none"
  stroke="currentColor"
  stroke-width="1.75"
  stroke-linecap="round"
  stroke-linejoin="round"
  role={label ? 'img' : undefined}
  aria-label={label}
  aria-hidden={label ? undefined : 'true'}
>
  {#each shapes as shape}
    {#if shape.tag === 'path'}
      <path {...shape.attrs} />
    {:else if shape.tag === 'circle'}
      <circle {...shape.attrs} />
    {:else if shape.tag === 'rect'}
      <rect {...shape.attrs} />
    {:else if shape.tag === 'polygon'}
      <polygon {...shape.attrs} />
    {/if}
  {/each}
</svg>

<style>
  .vv-icon {
    flex-shrink: 0;
    display: inline-block;
    vertical-align: middle;
  }

  .vv-icon-sm {
    width: var(--icon-sm);
    height: var(--icon-sm);
  }

  .vv-icon-md {
    width: var(--icon-md);
    height: var(--icon-md);
  }

  .vv-icon-lg {
    width: var(--icon-lg);
    height: var(--icon-lg);
  }
</style>
