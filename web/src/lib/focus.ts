export function hasOpenDialog(): boolean {
  return typeof document !== 'undefined' && Boolean(document.querySelector('dialog[open]'));
}

/**
 * Pick the row index to focus after removing `removedIndex`: prefers the same
 * clamped slot if enabled, then searches outward (forward before backward),
 * returning -1 when no enabled row remains.
 */
export function pickFocusIndexAfterRemoval(
  enabledFlags: readonly boolean[],
  removedIndex: number
): number {
  const n = enabledFlags.length;
  if (n === 0) return -1;
  const clamped = Math.min(Math.max(0, removedIndex), n - 1);
  if (enabledFlags[clamped]) return clamped;
  for (let offset = 1; offset < n; offset++) {
    if (clamped + offset < n && enabledFlags[clamped + offset]) return clamped + offset;
    if (clamped - offset >= 0 && enabledFlags[clamped - offset]) return clamped - offset;
  }
  return -1;
}

export function focusAfterRowRemoval(
  container: HTMLElement | null,
  actionSelector: string,
  removedIndex: number,
  fallbackTarget?: HTMLElement | string | null
): boolean {
  if (!container) return false;
  const slots = Array.from(container.querySelectorAll<HTMLElement>(actionSelector));
  const entries: Array<{ el: HTMLElement; enabled: boolean }> = [];
  for (const slot of slots) {
    const el =
      slot.matches('button, a[href], input, select, textarea, [tabindex]')
        ? slot
        : slot.querySelector<HTMLElement>('button, a[href], input, select, textarea, [tabindex]');
    if (!el || !el.isConnected) continue;
    if (el.getBoundingClientRect().height <= 0) continue;
    const enabled = !el.hasAttribute('disabled') && el.getAttribute('aria-disabled') !== 'true';
    entries.push({ el, enabled });
  }
  const targetIdx = pickFocusIndexAfterRemoval(
    entries.map((e) => e.enabled),
    removedIndex
  );
  if (targetIdx >= 0) {
    entries[targetIdx].el.focus({ preventScroll: true });
    return true;
  }
  let explicitFallback: HTMLElement | null = null;
  if (typeof fallbackTarget === 'string' && fallbackTarget) {
    explicitFallback =
      container.querySelector<HTMLElement>(fallbackTarget) ??
      (typeof document !== 'undefined' ? document.querySelector<HTMLElement>(fallbackTarget) : null);
  } else if (fallbackTarget instanceof HTMLElement && fallbackTarget.isConnected) {
    explicitFallback = fallbackTarget;
  }
  const heading =
    (explicitFallback && isElementVisibleForFocus(explicitFallback) ? explicitFallback : null) ??
    container.querySelector<HTMLElement>('.vv-dialog-title[tabindex="-1"]') ??
    container.querySelector<HTMLElement>('dialog[open]') ??
    container.querySelector<HTMLElement>('h2[tabindex="-1"], h3[tabindex="-1"], h1[tabindex="-1"]') ??
    container.closest('main')?.querySelector<HTMLElement>('h1[tabindex="-1"]') ??
    null;
  if (heading) {
    if (!heading.hasAttribute('tabindex') && /^H[1-6]$/.test(heading.tagName)) {
      heading.setAttribute('tabindex', '-1');
    }
    heading.focus({ preventScroll: true });
    return true;
  }
  return false;
}

/**
 * Until the next frame Chrome keeps `document.activeElement` on a detached node
 * or a button inside a just-closed `<dialog>`, so checking `<body>` alone misses
 * lost focus.
 */
export function focusIsLost(): boolean {
  const active = document.activeElement;
  return (
    !active ||
    active === document.body ||
    active === document.documentElement ||
    !active.isConnected ||
    Boolean(active.closest('dialog:not([open])'))
  );
}

export interface FocusDescriptor {
  tag: string;
  href?: string;
  ariaLabel?: string;
  role?: string;
  text?: string;
  nth?: number;
}

function normalizeLabelText(raw: string | null | undefined): string {
  return (raw || '').replace(/\s+/g, ' ').trim().slice(0, 120);
}

function isElementVisibleForFocus(el: HTMLElement): boolean {
  if (!el.isConnected) return false;
  if (el.hasAttribute('hidden') || el.closest('[hidden], [inert], dialog:not([open])')) {
    return false;
  }
  if (typeof window !== 'undefined' && typeof window.getComputedStyle === 'function') {
    let cur: HTMLElement | null = el;
    while (cur && cur !== document.documentElement) {
      const style = window.getComputedStyle(cur);
      if (style.display === 'none' || style.visibility === 'hidden') {
        return false;
      }
      cur = cur.parentElement;
    }
  }
  return true;
}

function isElementDisabled(el: HTMLElement): boolean {
  return el.hasAttribute('disabled') || el.getAttribute('aria-disabled') === 'true';
}

function matchesFocusDescriptor(el: HTMLElement, desc: FocusDescriptor): boolean {
  if (el.tagName !== desc.tag) return false;
  if (desc.href !== undefined) {
    return (el.getAttribute('href') || '') === desc.href;
  }
  if (desc.ariaLabel !== undefined) {
    return (el.getAttribute('aria-label') || '') === desc.ariaLabel;
  }
  if (desc.role !== undefined && (el.getAttribute('role') || '') !== desc.role) {
    return false;
  }
  if (desc.text !== undefined) {
    return normalizeLabelText(el.textContent) === desc.text;
  }
  return false;
}

export function captureFocusDescriptor(
  active: Element | null,
  root: HTMLElement | null
): FocusDescriptor | null {
  if (!active || !root || !(active instanceof HTMLElement)) return null;
  if (!root.contains(active)) return null;
  if (active.tagName === 'H1' || active.closest('dialog')) return null;
  if (!isElementVisibleForFocus(active) || isElementDisabled(active)) return null;

  const tag = active.tagName;
  const href = tag === 'A' ? active.getAttribute('href') ?? undefined : undefined;
  const ariaLabel = active.getAttribute('aria-label')?.trim() || undefined;
  const role = active.getAttribute('role')?.trim() || undefined;
  const text = normalizeLabelText(active.textContent) || undefined;

  let base: FocusDescriptor;
  if (href) {
    base = { tag, href };
  } else if (ariaLabel) {
    base = { tag, ariaLabel };
  } else if (text) {
    base = role ? { tag, role, text } : { tag, text };
  } else {
    return null;
  }

  const peers = Array.from(root.querySelectorAll<HTMLElement>(tag.toLowerCase())).filter(
    (el) => isElementVisibleForFocus(el) && !isElementDisabled(el) && matchesFocusDescriptor(el, base)
  );
  const idx = peers.indexOf(active);
  return idx > 0 ? { ...base, nth: idx } : base;
}

export function findFocusTarget(
  root: HTMLElement | null,
  desc: FocusDescriptor | null | undefined
): HTMLElement | null {
  if (!root || !desc) return null;
  const candidates = Array.from(root.querySelectorAll<HTMLElement>(desc.tag.toLowerCase())).filter(
    (el) => isElementVisibleForFocus(el) && !isElementDisabled(el) && matchesFocusDescriptor(el, desc)
  );
  if (candidates.length === 0) return null;
  const wanted = typeof desc.nth === 'number' && desc.nth >= 0 ? desc.nth : 0;
  return candidates[wanted] ?? candidates[0] ?? null;
}

/**
 * Chrome starts matching :focus-visible on a clicked button as soon as any key is
 * pressed, so :focus-visible alone can't tell a clicked control from one reached
 * with Tab. This remembers which element last took focus while a pointer was the
 * latest input.
 */
export function createPointerFocusTracker() {
  let pointerIsLatestInput = false;
  let pointerFocused: unknown = null;
  return {
    /** `focusedTarget` is the already-focused element the press landed in, if any. */
    pointerDown(focusedTarget: unknown) {
      pointerIsLatestInput = true;
      if (focusedTarget) pointerFocused = focusedTarget;
    },
    keyDown() {
      pointerIsLatestInput = false;
    },
    focusIn(target: unknown) {
      pointerFocused = pointerIsLatestInput ? target : null;
    },
    isPointerFocused(el: unknown): boolean {
      return el != null && el === pointerFocused;
    },
  };
}

const pointerFocus = createPointerFocusTracker();
let pointerFocusInstalled = false;

/** Idempotent; call before relying on isKeyboardFocusedControl. */
export function installPointerFocusTracking(): void {
  if (pointerFocusInstalled || typeof window === 'undefined') return;
  pointerFocusInstalled = true;
  window.addEventListener(
    'pointerdown',
    (e) => {
      const active = document.activeElement;
      const landedInActive =
        active && active !== document.body && e.target instanceof Node && active.contains(e.target);
      pointerFocus.pointerDown(landedInActive ? active : null);
    },
    true
  );
  window.addEventListener('keydown', () => pointerFocus.keyDown(), true);
  window.addEventListener('focusin', (e) => pointerFocus.focusIn(e.target), true);
}

/** True when `el` should handle Space itself: it was reached by keyboard, not clicked. */
export function isKeyboardFocusedControl(el: Element | null): boolean {
  return Boolean(
    el &&
      el.matches(':focus-visible') &&
      !el.hasAttribute('data-vv-pointer-focus') &&
      !pointerFocus.isPointerFocused(el)
  );
}

// Suppresses the focus ring on pointer-triggered focus while preserving :focus-visible for keyboard.
export function focusRespectingModality(el: HTMLElement, viaKeyboard: boolean): boolean {
  if (!el || !el.isConnected) return false;
  if (!viaKeyboard) {
    el.setAttribute('data-vv-pointer-focus', '');
  } else {
    el.removeAttribute('data-vv-pointer-focus');
  }
  el.focus({ preventScroll: true });
  if (!viaKeyboard) {
    if (document.activeElement === el || el.matches?.(':focus')) {
      el.addEventListener('blur', () => el.removeAttribute('data-vv-pointer-focus'), { once: true });
    } else {
      el.removeAttribute('data-vv-pointer-focus');
    }
  }
  return document.activeElement === el;
}

export function focusPageHeading(root: HTMLElement | null, viaKeyboard: boolean): boolean {
  if (!root) return false;
  const headings = Array.from(root.querySelectorAll<HTMLElement>('h1'));
  const target = headings.find((h) => isElementVisibleForFocus(h));
  if (!target) return false;
  if (!target.hasAttribute('tabindex')) {
    target.setAttribute('tabindex', '-1');
  }
  return focusRespectingModality(target, viaKeyboard);
}

export function focusFirstInvalidField(
  container?: HTMLElement | null,
  fallbackSelector?: string
): boolean {
  const root =
    container ??
    (typeof document !== 'undefined'
      ? (Array.from(document.querySelectorAll<HTMLElement>('dialog[open]')).at(-1) ?? null)
      : null);
  if (!root) return false;

  const focusableQuery =
    'input:not([disabled]):not([readonly]), textarea:not([disabled]):not([readonly]), select:not([disabled]), button[role="switch"]:not([disabled]), input:not([disabled]), textarea:not([disabled]), button:not([disabled])';

  const invalidEls = Array.from(
    root.querySelectorAll<HTMLElement>('[aria-invalid="true"], [data-invalid="true"]')
  );
  for (const el of invalidEls) {
    const target = el.matches(focusableQuery)
      ? el
      : el.querySelector<HTMLElement>(focusableQuery);
    if (target && isElementVisibleForFocus(target) && !isElementDisabled(target)) {
      target.focus();
      return true;
    }
  }

  if (fallbackSelector) {
    const fallbacks = Array.from(root.querySelectorAll<HTMLElement>(fallbackSelector));
    const target = fallbacks.find((el) => isElementVisibleForFocus(el) && !isElementDisabled(el));
    if (target) {
      target.focus();
      return true;
    }
  }

  return false;
}
