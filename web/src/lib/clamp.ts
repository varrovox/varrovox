export interface ClampParams {
  text: string;
  expanded: boolean;
  onChange: (overflows: boolean) => void;
}

/**
 * Svelte action that measures whether a line-clamped paragraph overflows its box
 * and re-checks on element resize or text/collapse changes.
 */
export function measureClamp(node: HTMLElement, initial: ClampParams) {
  let params = initial;
  let rafId = 0;

  function check() {
    rafId = 0;
    if (params.expanded) return;
    // 1px tolerance absorbs subpixel line-height rounding across DPRs.
    params.onChange(node.scrollHeight > node.clientHeight + 1);
  }

  function schedule() {
    if (rafId) cancelAnimationFrame(rafId);
    if (typeof requestAnimationFrame === 'function') {
      rafId = requestAnimationFrame(check);
    } else {
      check();
    }
  }

  let ro: ResizeObserver | null = null;
  if (typeof ResizeObserver !== 'undefined') {
    ro = new ResizeObserver(() => schedule());
    ro.observe(node);
  }

  const onWindowResize = () => schedule();
  if (!ro && typeof window !== 'undefined') {
    window.addEventListener('resize', onWindowResize);
  }

  schedule();

  return {
    update(next: ClampParams) {
      const textChanged = next.text !== params.text;
      const collapsed = params.expanded && !next.expanded;
      params = next;
      if (textChanged || collapsed) {
        schedule();
      }
    },
    destroy() {
      if (rafId && typeof cancelAnimationFrame === 'function') {
        cancelAnimationFrame(rafId);
      }
      ro?.disconnect();
      if (!ro && typeof window !== 'undefined') {
        window.removeEventListener('resize', onWindowResize);
      }
    },
  };
}
