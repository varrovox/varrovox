/**
 * Pick the row index to focus after removing the item at `removedIndex`, given an array of
 * row-aligned enabled flags for the remaining rows.
 * - Prefers `clamped = min(max(0, removedIndex), n - 1)` when enabled.
 * - Otherwise picks the nearest enabled row (searching forward then backward at each distance).
 * - Returns -1 when no enabled control remains (caller falls back to the dialog heading).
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

/**
 * Move focus after a list row is removed inside an open dialog/sheet:
 * indexes by row (preserving disabled slots so row indices do not shift), focuses that
 * row's control or the nearest enabled control, or falls back to the sheet's heading
 * (tabindex="-1") when no enabled row control remains.
 */
export function focusAfterRowRemoval(
  container: HTMLElement | null,
  actionSelector: string,
  removedIndex: number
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
  const heading =
    container.querySelector<HTMLElement>('.vv-dialog-title[tabindex="-1"]') ??
    container.querySelector<HTMLElement>('dialog[open]');
  if (heading) {
    heading.focus({ preventScroll: true });
    return true;
  }
  return false;
}

/**
 * True when keyboard focus has nowhere to be: on <body>, or still reported on an element that
 * can no longer hold it. Until the next frame Chrome keeps `document.activeElement` on an
 * element that has just left the page, or on a button inside a dialog that has just closed, so
 * a check against <body> alone passes too early.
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

export function isElementVisibleForFocus(el: HTMLElement): boolean {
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

/**
 * Snapshot a remount-safe descriptor for an interactive element inside `root` so
 * navigating Back can restore focus to the control the user left.
 */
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

/**
 * Find the matching control inside `root` for a saved FocusDescriptor.
 */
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
 * Focus an element without drawing a focus ring when the navigation came from a pointer tap;
 * keyboard navigations keep the native `:focus-visible` indicator.
 */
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

/**
 * Focus the first visible page `<h1>` inside `root` (ensuring `tabindex="-1"`).
 */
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

/**
 * Focus the first invalid control inside `container` (or the topmost open `<dialog>`)
 * after a failed form validation so keyboard users land directly on what needs fixing.
 */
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
