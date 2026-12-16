import { onDestroy } from 'svelte';
import {
  copyTextToClipboard,
  preferNativeShare,
  shareActionIcon,
  shareActionLabel,
  shareLink,
  type SharePayload,
  type ShareResult,
} from './share';

export function selectOnFocus(e: FocusEvent): void {
  const target = e.target;
  if (target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement) {
    target.select();
  }
}

export interface CopyFeedbackOptions {
  durationMs?: number;
  onNotify?: (msg: string, isErr?: boolean) => void;
}

export type CopyFeedback = ReturnType<typeof createCopyFeedback>;

export function createCopyFeedback(opts: CopyFeedbackOptions = {}) {
  const durationMs = opts.durationMs ?? 2000;
  const nativeShare = preferNativeShare();
  const shareLabel = shareActionLabel(nativeShare);
  const shareIcon = shareActionIcon(nativeShare);

  let copiedKey = $state('');
  let announcement = $state('');
  let timer: ReturnType<typeof setTimeout> | null = null;
  let destroyed = false;

  function clearTimer() {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
  }

  function reset() {
    clearTimer();
    copiedKey = '';
    announcement = '';
  }

  function arm(key: string, label?: string) {
    copiedKey = key;
    announcement = label ? `${label} copied` : 'Copied';
    clearTimer();
    timer = setTimeout(() => {
      timer = null;
      if (copiedKey === key) copiedKey = '';
      announcement = '';
    }, durationMs);
  }

  async function copy(
    value: string,
    copyOpts?: { key?: string; label?: string; errorMsg?: string }
  ): Promise<boolean> {
    const ok = await copyTextToClipboard(value);
    if (destroyed) return false;
    if (ok) {
      arm(copyOpts?.key ?? 'default', copyOpts?.label);
      return true;
    }
    opts.onNotify?.(copyOpts?.errorMsg ?? 'Could not copy to clipboard', true);
    return false;
  }

  async function share(payload: SharePayload): Promise<ShareResult> {
    const res = await shareLink(payload, { preferNative: nativeShare });
    if (destroyed) return res;
    if (res.outcome === 'copied') {
      arm('share', 'Link');
      opts.onNotify?.('Link copied');
    } else if (res.outcome === 'error') {
      opts.onNotify?.(res.error || 'Could not copy link', true);
    }
    return res;
  }

  function destroy() {
    destroyed = true;
    clearTimer();
  }

  onDestroy(destroy);

  return {
    nativeShare,
    shareLabel,
    shareIcon,
    get copied(): boolean {
      return copiedKey !== '';
    },
    get copiedKey(): string {
      return copiedKey;
    },
    get announcement(): string {
      return announcement;
    },
    isCopied(key = 'default'): boolean {
      return copiedKey === key;
    },
    copy,
    share,
    reset,
    destroy,
  };
}
