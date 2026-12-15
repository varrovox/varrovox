export const SHARE_APP_TITLE = 'Varrovox';

export interface SharePayload {
  title: string;
  url: string;
}

export interface ShareLocation {
  origin: string;
  pathname: string;
}

export interface ShareEnv {
  navigator?: {
    share?: (data: { title?: string; text?: string; url?: string }) => Promise<void>;
    clipboard?: {
      writeText?: (text: string) => Promise<void>;
    };
  };
  matchMedia?: (query: string) => { matches: boolean };
  execCopy?: (text: string) => boolean;
}

export type ShareOutcome = 'shared' | 'copied' | 'cancelled' | 'error';

export interface ShareResult {
  outcome: ShareOutcome;
  error?: string;
}

function normalizeShareHashPath(raw: string): string {
  const stripped = (raw || '').replace(/^#/, '').trim();
  if (!stripped || stripped === '/') return '/';
  const qIdx = stripped.indexOf('?');
  const rawPath = qIdx >= 0 ? stripped.slice(0, qIdx) : stripped;
  const rawQuery = qIdx >= 0 ? stripped.slice(qIdx + 1) : '';
  let normPath = '/';
  if (rawPath && rawPath !== '/') {
    const withSlash = rawPath.startsWith('/') ? rawPath : `/${rawPath}`;
    normPath = withSlash.length > 1 ? withSlash.replace(/\/+$/, '') || '/' : '/';
  }
  return rawQuery ? `${normPath}?${rawQuery}` : normPath;
}

/**
 * Build an absolute shareable URL for a Varrovox hash route (e.g. `/books/unsouled`
 * or `/?q=dune&format=synced`), omitting unrelated document query strings.
 */
export function buildShareUrl(hashPath: string, loc?: ShareLocation): string {
  const base =
    loc ??
    (typeof window !== 'undefined' && window.location
      ? { origin: window.location.origin, pathname: window.location.pathname }
      : { origin: '', pathname: '/' });
  const norm = normalizeShareHashPath(hashPath);
  const pathname = base.pathname || '/';
  return `${base.origin}${pathname}#${norm}`;
}

/**
 * Strip device-local `offline=1` from a Library share path when other search/filter
 * parameters are present, while preserving it if `offline=1` is the sole filter.
 */
export function sanitizeShareShelfPath(hashPath: string): { path: string; strippedOffline: boolean } {
  const norm = normalizeShareHashPath(hashPath);
  const qIdx = norm.indexOf('?');
  if (qIdx < 0) return { path: norm, strippedOffline: false };
  const pathOnly = norm.slice(0, qIdx) || '/';
  if (pathOnly !== '/') return { path: norm, strippedOffline: false };

  const params = new URLSearchParams(norm.slice(qIdx + 1));
  if (!params.has('offline')) return { path: norm, strippedOffline: false };

  const otherKeys = Array.from(params.keys()).filter((k) => k !== 'offline');
  if (otherKeys.length === 0) return { path: norm, strippedOffline: false };

  params.delete('offline');
  const nextQs = params.toString();
  return {
    path: nextQs ? `/?${nextQs}` : '/',
    strippedOffline: true,
  };
}

function joinShareTitle(parts: readonly string[]): string {
  const clean = parts.map((p) => p.trim()).filter(Boolean);
  if (clean.length === 0) return SHARE_APP_TITLE;
  return `${clean.join(' · ')} · ${SHARE_APP_TITLE}`;
}

export function buildBookSharePayload(
  opts: {
    slug: string;
    title: string;
    author?: string;
    chapterFile?: string;
    chapterTitle?: string;
  },
  loc?: ShareLocation
): SharePayload {
  const encSlug = encodeURIComponent(opts.slug);
  const cleanTitle = (opts.title || '').trim() || 'Book';
  const cleanAuthor = (opts.author || '').trim();
  const cleanChapterFile = (opts.chapterFile || '').trim();
  const cleanChapterTitle = (opts.chapterTitle || '').trim();

  if (cleanChapterFile) {
    const label = cleanChapterTitle ? `${cleanTitle} — ${cleanChapterTitle}` : cleanTitle;
    return {
      title: joinShareTitle([label]),
      url: buildShareUrl(`/books/${encSlug}/listen/${encodeURIComponent(cleanChapterFile)}`, loc),
    };
  }

  const label = cleanAuthor ? `${cleanTitle} by ${cleanAuthor}` : cleanTitle;
  return {
    title: joinShareTitle([label]),
    url: buildShareUrl(`/books/${encSlug}`, loc),
  };
}

export function buildEntitySharePayload(
  kind: 'series' | 'authors' | 'collections',
  opts: { slug: string; name: string },
  loc?: ShareLocation
): SharePayload {
  const fallback = kind === 'series' ? 'Series' : kind === 'authors' ? 'Author' : 'Collection';
  const cleanName = (opts.name || '').trim() || fallback;
  return {
    title: joinShareTitle([cleanName]),
    url: buildShareUrl(`/${kind}/${encodeURIComponent(opts.slug)}`, loc),
  };
}

export function buildShelfSharePayload(
  opts: {
    path: string;
    query?: string;
    filterLabels?: readonly string[];
    tabLabel?: string;
  },
  loc?: ShareLocation
): SharePayload {
  const { path, strippedOffline } = sanitizeShareShelfPath(opts.path);
  const q = (opts.query || '').trim();
  const filters = (opts.filterLabels || []).filter(
    (label) => !(strippedOffline && label === 'Saved offline')
  );
  const parts: string[] = [];
  if (opts.tabLabel) {
    parts.push(q ? `${opts.tabLabel}: ${q}` : opts.tabLabel);
  } else if (q) {
    parts.push(q);
  }
  for (const f of filters) {
    if (f.trim()) parts.push(f.trim());
  }
  return {
    title: joinShareTitle(parts),
    url: buildShareUrl(path, loc),
  };
}

/**
 * Prefer the native OS share sheet on touch-primary devices (iOS/Android PWAs)
 * when Web Share API is available; prefer one-click Copy link on desktop.
 */
export function preferNativeShare(env?: ShareEnv): boolean {
  const nav = env?.navigator ?? (typeof navigator !== 'undefined' ? navigator : undefined);
  if (!nav || typeof nav.share !== 'function') return false;
  const mm =
    env?.matchMedia ??
    (typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia.bind(window)
      : undefined);
  if (!mm) return false;
  try {
    return Boolean(mm('(pointer: coarse)').matches);
  } catch {
    return false;
  }
}

export function shareActionLabel(native = preferNativeShare()): string {
  return native ? 'Share' : 'Copy link';
}

export function shareActionIcon(native = preferNativeShare()): 'share' | 'copy' {
  return native ? 'share' : 'copy';
}

function legacyExecCopy(text: string): boolean {
  if (typeof document === 'undefined' || !document.body) return false;
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', '');
  ta.style.position = 'fixed';
  ta.style.top = '-9999px';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  try {
    ta.focus();
    ta.select();
    return typeof document.execCommand === 'function' && document.execCommand('copy');
  } catch {
    return false;
  } finally {
    document.body.removeChild(ta);
  }
}

/**
 * Share or copy a link:
 * - On touch devices with Web Share API, opens the native share sheet (`cancelled` on AbortError,
 *   falling back to clipboard on unexpected errors).
 * - On desktop or when Web Share API is unavailable, copies directly to clipboard (with a
 *   legacy textarea fallback for non-HTTPS LAN origins).
 */
export async function shareLink(
  payload: SharePayload,
  opts?: { preferNative?: boolean; env?: ShareEnv }
): Promise<ShareResult> {
  const nav = opts?.env?.navigator ?? (typeof navigator !== 'undefined' ? navigator : undefined);
  const useNative = opts?.preferNative ?? preferNativeShare(opts?.env);

  if (useNative && nav && typeof nav.share === 'function') {
    try {
      await nav.share({ title: payload.title, url: payload.url });
      return { outcome: 'shared' };
    } catch (err: unknown) {
      if (err && typeof err === 'object' && 'name' in err && (err as { name?: string }).name === 'AbortError') {
        return { outcome: 'cancelled' };
      }
      // Fall through to clipboard copy if the OS share call failed unexpectedly.
    }
  }

  if (nav?.clipboard && typeof nav.clipboard.writeText === 'function') {
    try {
      await nav.clipboard.writeText(payload.url);
      return { outcome: 'copied' };
    } catch {
      // Try legacy fallback below.
    }
  }

  const execCopy = opts?.env?.execCopy ?? legacyExecCopy;
  if (execCopy(payload.url)) {
    return { outcome: 'copied' };
  }

  return { outcome: 'error', error: 'Could not copy link' };
}
