<script lang="ts">
  import ShelfPicker from './ShelfPicker.svelte';

  interface Props {
    selectedTags: readonly string[];
    allTags: readonly string[];
    tagHints?: Record<string, string>;
    disabled?: boolean;
    /** Reset custom input and error when this key changes (e.g. entity slug). */
    resetKey?: string;
    /**
     * Perform the shelf mutation. Throwing rolls back custom-tag input on error and displays
     * the error inline (when `showInlineError` is true) and/or via `onNotify`.
     */
    onApply: (tag: string, enabled: boolean) => Promise<void>;
    showInlineError?: boolean;
    onNotify?: (msg: string, isErr?: boolean) => void;
  }

  let {
    selectedTags,
    allTags,
    tagHints,
    disabled = false,
    resetKey,
    onApply,
    showInlineError = false,
    onNotify,
  }: Props = $props();

  let customTag = $state('');
  let busyTag = $state('');
  let error = $state('');
  let destroyed = false;

  $effect(() => {
    void resetKey;
    customTag = '';
    busyTag = '';
    error = '';
  });

  $effect(() => {
    return () => {
      destroyed = true;
    };
  });

  async function applyChange(tag: string, enabled: boolean, busyKey: string) {
    if (disabled || busyTag) return;
    const clean = tag.trim().toLowerCase();
    if (!clean) return;
    const reqKey = resetKey;
    busyTag = busyKey;
    error = '';
    try {
      await onApply(clean, enabled);
    } catch (e: unknown) {
      if (destroyed || resetKey !== reqKey) return;
      if (busyKey === '__custom__') {
        customTag = clean;
      }
      const msg = e instanceof Error && e.message ? e.message : 'Could not update shelves.';
      if (showInlineError) error = msg;
      onNotify?.(msg, true);
    } finally {
      if (!destroyed && resetKey === reqKey) {
        busyTag = '';
      }
    }
  }
</script>

<ShelfPicker
  {selectedTags}
  {allTags}
  {tagHints}
  bind:customTag
  busy={disabled}
  {busyTag}
  {error}
  onToggleTag={(tag, enabled) => void applyChange(tag, enabled, tag)}
  onAddTag={(tag) => void applyChange(tag, true, '__custom__')}
/>
