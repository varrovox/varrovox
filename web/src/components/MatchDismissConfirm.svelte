<script lang="ts">
  import type { MatchSuggestionRow } from '../lib/api';
  import { formatMatchDismissMessage } from '../lib/matches';
  import { ConfirmDialog } from '../lib/ui';

  interface Props {
    open?: boolean;
    match: MatchSuggestionRow | null;
    busy?: boolean;
    onconfirm: () => void | Promise<void>;
    onafterconfirm?: () => void;
    oncancel?: () => void;
  }

  let {
    open = $bindable(false),
    match,
    busy = false,
    onconfirm,
    onafterconfirm,
    oncancel,
  }: Props = $props();
</script>

<ConfirmDialog
  bind:open
  title="Dismiss suggested match?"
  message={formatMatchDismissMessage(match)}
  confirmLabel="Dismiss match"
  cancelLabel="Keep"
  tone="danger"
  {busy}
  {onconfirm}
  {onafterconfirm}
  {oncancel}
/>
