<script lang="ts">
  import { Button, Field, ToggleRow } from '../lib/ui';

  const SUGGESTED_TAGS = ['kids', 'family', 'fiction', 'nonfiction'];

  interface Props {
    selectedTags: readonly string[];
    allTags: readonly string[];
    customTag?: string;
    /** Optional per-shelf secondary line (e.g. "3 of 12 books" when applied to part of a series). */
    tagHints?: Record<string, string>;
    /** Disable all controls while a form saves. */
    busy?: boolean;
    /** Immediate-mode busy shelf: keeps that switch focusable with aria-busy and holds others. */
    busyTag?: string;
    error?: string;
    /** Draft-mode callback receiving the next full list of tags. */
    onChange?: (nextTags: string[]) => void;
    /** Immediate-mode callback fired when a single switch toggles. */
    onToggleTag?: (tag: string, enabled: boolean) => void;
    /** Immediate-mode callback fired when adding a custom shelf name. */
    onAddTag?: (tag: string) => void;
  }

  let {
    selectedTags,
    allTags,
    customTag = $bindable(''),
    tagHints,
    busy = false,
    busyTag = '',
    error = '',
    onChange,
    onToggleTag,
    onAddTag,
  }: Props = $props();

  let listEl = $state<HTMLDivElement | null>(null);
  let anyBusy = $derived(busy || Boolean(busyTag));

  let tagChoices = $derived.by(() => {
    const set = new Set<string>();
    for (const raw of [...SUGGESTED_TAGS, ...allTags, ...selectedTags]) {
      const t = raw.trim().toLowerCase();
      if (t) set.add(t);
    }
    if (tagHints) {
      for (const raw of Object.keys(tagHints)) {
        const t = raw.trim().toLowerCase();
        if (t) set.add(t);
      }
    }
    return Array.from(set).sort();
  });

  function toggleTag(tag: string, enabled: boolean) {
    if (anyBusy) return;
    const t = tag.trim().toLowerCase();
    if (!t) return;
    if (onToggleTag) {
      onToggleTag(t, enabled);
      return;
    }
    if (!onChange) return;
    if (enabled) {
      if (!selectedTags.includes(t)) {
        onChange([...selectedTags, t]);
      }
    } else {
      onChange(selectedTags.filter((x) => x !== t));
    }
  }

  function addCustomTag() {
    if (anyBusy) return;
    const t = customTag.trim().toLowerCase();
    if (!t) return;
    if (onAddTag) {
      customTag = '';
      onAddTag(t);
      return;
    }
    if (onChange && !selectedTags.includes(t)) {
      onChange([...selectedTags, t]);
    }
    customTag = '';
  }

  export function focusFirstShelf() {
    listEl?.querySelector<HTMLElement>('[role="switch"]')?.focus({ preventScroll: true });
  }
</script>

<div class="sp-root">
  <div class="sp-list" bind:this={listEl}>
    {#each tagChoices as tag (tag)}
      <ToggleRow
        label={tag}
        hint={tagHints?.[tag]}
        checked={selectedTags.includes(tag)}
        controlled
        busy={busy || busyTag === tag}
        disabled={Boolean(busyTag) && busyTag !== tag}
        onchange={(v) => toggleTag(tag, v)}
      />
    {/each}
  </div>

  <Field
    label="Another shelf"
    placeholder="classics"
    bind:value={customTag}
    readonly={anyBusy}
    onkeydown={(e) => {
      if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229) {
        e.preventDefault();
        addCustomTag();
      }
    }}
  >
    {#snippet action()}
      <Button
        variant="secondary"
        busy={busy || busyTag === '__custom__'}
        disabled={Boolean(busyTag) && busyTag !== '__custom__'}
        onclick={addCustomTag}
      >
        Add
      </Button>
    {/snippet}
  </Field>

  {#if error}
    <p class="sp-error" role="alert">{error}</p>
  {/if}
</div>

<style>
  .sp-root {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .sp-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .sp-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
  }
</style>
