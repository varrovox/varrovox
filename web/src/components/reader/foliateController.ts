// @ts-expect-error -- foliate-js/overlayer.js has no bundled TypeScript declarations
import { Overlayer } from 'foliate-js/overlayer.js';
import { targetPageForWrappedSpan } from '../../lib/readerSync';

const DEFAULT_OUTLINE_COLOR = '#16171a';
const outlineColorProviders: Array<() => string> = [];
let overlayerWrapped = false;

function ensureOverlayerOutlineWrapped() {
  if (overlayerWrapped) return;
  const baseOutline = Overlayer?.outline;
  if (typeof baseOutline === 'function' && !(baseOutline as { __vvWrapped?: boolean }).__vvWrapped) {
    const wrapped = (rects: DOMRect[], options: Record<string, unknown> = {}) => {
      const provider = outlineColorProviders[outlineColorProviders.length - 1];
      const color = provider ? provider() || DEFAULT_OUTLINE_COLOR : DEFAULT_OUTLINE_COLOR;
      return baseOutline(rects, { color, width: 2, ...options });
    };
    (wrapped as { __vvWrapped?: boolean }).__vvWrapped = true;
    Overlayer.outline = wrapped;
  }
  overlayerWrapped = true;
}

/**
 * Register a scoped outline color provider for foliate-js search highlights.
 * Returns a cleanup callback to unregister on reader teardown.
 */
export function registerSearchOutlineColorProvider(getColor: () => string): () => void {
  ensureOverlayerOutlineWrapped();
  outlineColorProviders.push(getColor);
  return () => {
    const idx = outlineColorProviders.lastIndexOf(getColor);
    if (idx >= 0) outlineColorProviders.splice(idx, 1);
  };
}

export function isRendererDocMidParse(renderer: any): boolean {
  const contents = renderer?.getContents?.();
  if (!Array.isArray(contents) || contents.length === 0) return false;
  return contents.some((c: any) => c?.doc && !c.doc.body);
}

export function pruneDetachedDocs(viewEl: any, loadedDocs: Map<number, Document>): void {
  const activeIndices = new Set<number>(
    (viewEl?.renderer?.getContents?.() || []).map((x: any) => x.index)
  );
  if (activeIndices.size === 0) return;
  for (const [k, d] of loadedDocs) {
    if (!activeIndices.has(k) || !d.defaultView) {
      loadedDocs.delete(k);
    }
  }
}

export function extractFirstVisibleSpan(range: Range | null, doc: Document | null): Element | null {
  if (!doc) return null;
  if (range) {
    const startNode = range.startContainer;
    const startEl = startNode.nodeType === 1 ? (startNode as Element) : startNode.parentElement;
    const direct = startEl?.closest?.('span[id^="p"]');
    if (direct) return direct;
    const spans = doc.querySelectorAll('span[id^="p"]');
    for (const sp of spans) {
      try {
        if (range.intersectsNode(sp)) return sp;
      } catch {}
    }
  }
  return doc.querySelector('span[id^="p"]');
}

export interface ViewportFollowResult {
  scrolledOrTurned: boolean;
  spansMultiplePages: boolean;
  firstPage: number;
  currentPage: number;
}

/**
 * Scroll or turn page inside foliate-js to bring `el` into the visible viewport.
 *
 * INVARIANT (AGENTS.md #2): foliate-js renders an entire chapter inside one wide (paginated)
 * or tall (scrolled) iframe, so `doc.defaultView.innerWidth` / `innerHeight` equals the ENTIRE
 * chapter, NEVER the visible viewport. Always compare against `renderer.scrolled`, `renderer.page`,
 * `renderer.size`, `renderer.start`, and `renderer.end`.
 */
export function scrollElementIntoFoliateViewport(
  renderer: any,
  el: Element
): ViewportFollowResult {
  if (!renderer.scrolled) {
    const rects = el.getClientRects ? Array.from(el.getClientRects()) : [];
    const pageSize = typeof renderer.size === 'number' ? renderer.size : 0;
    const curPage = typeof renderer.page === 'number' ? renderer.page : -1;
    const { firstPage, spansMultiplePages } = targetPageForWrappedSpan(rects, pageSize, 0);
    if (firstPage < 0 || firstPage !== curPage) {
      renderer.scrollToAnchor?.(el, false);
      return {
        scrolledOrTurned: true,
        spansMultiplePages,
        firstPage,
        currentPage: curPage,
      };
    }
    return {
      scrolledOrTurned: false,
      spansMultiplePages,
      firstPage,
      currentPage: curPage,
    };
  }

  const rect = el.getBoundingClientRect();
  const viewStart = typeof renderer.start === 'number' ? renderer.start : 0;
  const viewEnd =
    typeof renderer.end === 'number' ? renderer.end : viewStart + (renderer.size || 0);
  const offscreen =
    viewEnd <= viewStart || rect.top < viewStart + 20 || rect.bottom > viewEnd - 44;
  if (offscreen) {
    renderer.scrollToAnchor?.(el, false);
  }
  return {
    scrolledOrTurned: offscreen,
    spansMultiplePages: false,
    firstPage: -1,
    currentPage: -1,
  };
}

export function measureSelectedSentence(
  renderer: any,
  stageEl: HTMLElement | null,
  span: HTMLElement | null,
  doc: Document | null,
  spineIndex?: number
): { visible: boolean; place: 'bottom' | 'top' } {
  if (!span || !span.isConnected || !stageEl) return { visible: false, place: 'bottom' };
  const stageRect = stageEl.getBoundingClientRect();
  if (stageRect.height <= 0) return { visible: false, place: 'bottom' };
  const stageStyle = typeof window !== 'undefined' ? window.getComputedStyle(stageEl) : null;
  const padTop = stageStyle ? parseFloat(stageStyle.paddingTop) || 0 : 0;
  const padBottom = stageStyle ? parseFloat(stageStyle.paddingBottom) || 0 : 0;
  const contentTop = stageRect.top + padTop;
  const contentBottom = stageRect.bottom - padBottom;
  if (contentBottom <= contentTop) return { visible: false, place: 'bottom' };
  if (typeof spineIndex === 'number' && renderer?.getContents) {
    const activeContents = renderer.getContents() as Array<{ index: number }> | undefined;
    if (activeContents && activeContents.length > 0 && !activeContents.some((c) => c.index === spineIndex)) {
      return { visible: false, place: 'bottom' };
    }
  }
  const frameEl = doc?.defaultView?.frameElement as HTMLElement | null;
  const frameRect = frameEl?.getBoundingClientRect() ?? null;
  const offsetY = frameRect ? frameRect.top : 0;
  const rawRects = span.getClientRects ? Array.from(span.getClientRects()) : [];
  const isPaginated = Boolean(renderer && !renderer.scrolled);
  const pageSize = isPaginated && typeof renderer.size === 'number' ? renderer.size : 0;
  const curPage = isPaginated && typeof renderer.page === 'number' ? renderer.page : -1;
  const visibleRects = rawRects
    .filter((r) => {
      if (!(r.width > 0 && r.height > 0)) return false;
      if (isPaginated && pageSize > 0 && curPage >= 0) {
        // foliate-js lays out all columns in one wide iframe; keep only rects on the
        // visible column so a sentence wrapping to the next page does not pollute selTop.
        const page = Math.floor((r.left + Math.min(2, r.width / 2)) / pageSize) + 1;
        if (page !== curPage) return false;
      }
      const top = offsetY + r.top;
      const bottom = offsetY + r.bottom;
      return bottom > contentTop && top < contentBottom;
    })
    .map((r) => ({
      top: offsetY + r.top,
      bottom: offsetY + r.bottom,
    }));
  if (visibleRects.length === 0) {
    return { visible: false, place: 'bottom' };
  }
  const selTop = Math.min(...visibleRects.map((r) => r.top));
  const selBottom = Math.max(...visibleRects.map((r) => r.bottom));
  // Single-row desktop sentence bar is ~54px tall; two-row phone sentence bar is ~108px tall.
  const barZone = typeof window !== 'undefined' && window.innerWidth < 640 ? 124 : 84;
  if (selBottom <= contentBottom - barZone) return { visible: true, place: 'bottom' };
  const topClearance = selTop - contentTop;
  const bottomClearance = contentBottom - selBottom;
  return {
    visible: true,
    place: topClearance >= barZone || topClearance > bottomClearance ? 'top' : 'bottom',
  };
}

const GOTO_WATCHDOG_MS = 10000;

function settleOrTimeout(p: Promise<unknown>, ms: number): Promise<boolean> {
  return new Promise<boolean>((resolve, reject) => {
    const timer = setTimeout(() => resolve(false), ms);
    p.then(
      () => {
        clearTimeout(timer);
        resolve(true);
      },
      (err) => {
        clearTimeout(timer);
        reject(err);
      }
    );
  });
}

interface GoToTask {
  spineIndex: number;
  segId?: string;
  fromAudioFollow: boolean;
  resolvers: Array<() => void>;
}

export interface GoToQueueOptions {
  getViewEl: () => any;
  isDestroyed: () => boolean;
  waitForRendererBodyReady: () => Promise<void>;
  onAudioFollowStart: (spineIndex: number) => void;
  onSettled: (spineIndex: number, segId?: string) => void;
}

/**
 * Serialized navigation queue for `viewEl.renderer.goTo` with a 10s watchdog so a stalled
 * foliate-js section load can never wedge subsequent navigation or audio-follow turns.
 */
export function createGoToQueue(opts: GoToQueueOptions) {
  let inFlight: { spineIndex: number; segId?: string } | null = null;
  let activeResolvers: Array<() => void> = [];
  let pending: GoToTask | null = null;
  let lastRequested: { spineIndex: number; segId?: string } | null = null;

  function reset() {
    if (pending) {
      for (const r of pending.resolvers) r();
      pending = null;
    }
    if (activeResolvers.length > 0) {
      const resolvers = activeResolvers;
      activeResolvers = [];
      for (const r of resolvers) r();
    }
    inFlight = null;
    lastRequested = null;
  }

  function goTo(spineIndex: number, segId?: string, fromAudioFollow = false): Promise<void> {
    const viewEl = opts.getViewEl();
    if (!viewEl?.renderer || spineIndex < 0 || opts.isDestroyed()) return Promise.resolve();
    lastRequested = { spineIndex, segId };
    if (fromAudioFollow) {
      opts.onAudioFollowStart(spineIndex);
    }

    return new Promise<void>((resolve) => {
      if (inFlight) {
        if (!pending && inFlight.spineIndex === spineIndex && inFlight.segId === segId) {
          activeResolvers.push(resolve);
          return;
        }
        if (pending) {
          pending.spineIndex = spineIndex;
          pending.segId = segId;
          pending.fromAudioFollow = fromAudioFollow;
          pending.resolvers.push(resolve);
        } else {
          pending = { spineIndex, segId, fromAudioFollow, resolvers: [resolve] };
        }
        return;
      }

      const runQueue = async (first: GoToTask) => {
        let task: GoToTask | null = first;
        while (task) {
          const curView = opts.getViewEl();
          if (opts.isDestroyed() || !curView?.renderer) {
            for (const r of task.resolvers) r();
            break;
          }
          inFlight = { spineIndex: task.spineIndex, segId: task.segId };
          activeResolvers = task.resolvers;
          if (task.fromAudioFollow) {
            opts.onAudioFollowStart(task.spineIndex);
          }
          await opts.waitForRendererBodyReady();
          const readyView = opts.getViewEl();
          if (!opts.isDestroyed() && readyView?.renderer) {
            try {
              const targetSegId = task.segId;
              const turn: Promise<unknown> = targetSegId
                ? readyView.renderer.goTo({
                    index: task.spineIndex,
                    anchor: (doc: Document) => doc.getElementById(targetSegId) || doc.body,
                  })
                : readyView.renderer.goTo({ index: task.spineIndex });
              const settled = await settleOrTimeout(turn, GOTO_WATCHDOG_MS);
              if (!settled) {
                console.warn('goTo did not settle; releasing the navigation queue');
                const lateSpine = task.spineIndex;
                const lateSeg = task.segId;
                void turn.then(
                  () => {
                    const want = lastRequested;
                    if (opts.isDestroyed() || !want) return;
                    if (want.spineIndex !== lateSpine || want.segId !== lateSeg) {
                      void goTo(want.spineIndex, want.segId);
                    } else {
                      opts.onSettled(lateSpine, lateSeg);
                    }
                  },
                  () => {}
                );
              } else if (!opts.isDestroyed()) {
                opts.onSettled(task.spineIndex, task.segId);
              }
            } catch (e) {
              console.warn('goTo failed', e);
            }
          }
          const finishedResolvers = activeResolvers;
          activeResolvers = [];
          const next = pending;
          pending = null;
          if (next) {
            for (const r of finishedResolvers) r();
            task = next;
          } else {
            inFlight = null;
            for (const r of finishedResolvers) r();
            task = null;
          }
        }
      };

      void runQueue({ spineIndex, segId, fromAudioFollow, resolvers: [resolve] });
    });
  }

  return {
    get isInFlight(): boolean {
      return inFlight !== null;
    },
    goTo,
    reset,
  };
}
