export const NAV_STATE_KEY = '__vvNav';

export type ShelfTab = 'library' | 'series' | 'authors' | 'collections';

export type AdminTab = 'overview' | 'people' | 'libraries' | 'organize' | 'jobs' | 'system';

export type AppRoute =
  | { name: 'shelf'; tab: ShelfTab }
  | { name: 'admin'; tab: AdminTab }
  | { name: 'invite'; token: string }
  | { name: 'series'; slug: string; manage?: boolean }
  | { name: 'collection'; slug: string; manage?: boolean }
  | { name: 'author'; slug: string; manage?: boolean }
  | { name: 'book'; slug: string; manage?: boolean }
  | { name: 'studio'; slug: string }
  | { name: 'read'; slug: string; file: string; mode?: 'player' };

const ADMIN_TABS: ReadonlySet<AdminTab> = new Set([
  'overview',
  'people',
  'libraries',
  'organize',
  'jobs',
  'system',
]);

export function parseAdminTab(raw?: string | null): AdminTab {
  const clean = (raw || '').toLowerCase().trim() as AdminTab;
  return ADMIN_TABS.has(clean) ? clean : 'overview';
}

export function adminTabPath(tab: AdminTab): string {
  return tab === 'overview' ? '/admin' : `/admin/${tab}`;
}

export function safeDecodeURIComponent(part: string): string {
  try {
    return decodeURIComponent(part);
  } catch {
    return part;
  }
}

export function readNavStamp(state: unknown): number | null {
  if (!state || typeof state !== 'object') return null;
  const raw = (state as Record<string, unknown>)[NAV_STATE_KEY];
  return typeof raw === 'number' && Number.isInteger(raw) && raw >= 1 ? raw : null;
}

export function normalizeNavPath(raw?: string | null): string {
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

export function navPathname(raw?: string | null): string {
  const norm = normalizeNavPath(raw);
  const qIdx = norm.indexOf('?');
  return qIdx >= 0 ? norm.slice(0, qIdx) || '/' : norm;
}

function splitHashSegments(hash: string): string[] {
  const pathOnly = navPathname(hash);
  return pathOnly.split('/').filter(Boolean).map(safeDecodeURIComponent);
}

export function parseRouteHash(hash: string): AppRoute {
  const parts = splitHashSegments(hash);
  if (parts[0] === 'invite') {
    return { name: 'invite', token: parts[1] || '' };
  }
  if (parts[0] === 'admin') {
    return { name: 'admin', tab: parseAdminTab(parts[1]) };
  }
  if (parts[0] === 'books' && parts[1]) {
    if (parts[2] === 'manage') return { name: 'book', slug: parts[1], manage: true };
    if (parts[2] === 'studio') return { name: 'studio', slug: parts[1] };
    if (parts[2] === 'player') {
      return { name: 'read', slug: parts[1], file: parts[3] || '', mode: 'player' };
    }
    if (parts[2] === 'read' || parts[2] === 'listen') {
      return { name: 'read', slug: parts[1], file: parts[3] || '' };
    }
    return { name: 'book', slug: parts[1] };
  }
  if (parts[0] === 'series') {
    if (parts[1]) {
      if (parts[2] === 'manage') return { name: 'series', slug: parts[1], manage: true };
      return { name: 'series', slug: parts[1] };
    }
    return { name: 'shelf', tab: 'series' };
  }
  if (parts[0] === 'collections') {
    if (parts[1]) {
      if (parts[2] === 'manage') return { name: 'collection', slug: parts[1], manage: true };
      return { name: 'collection', slug: parts[1] };
    }
    return { name: 'shelf', tab: 'collections' };
  }
  if (parts[0] === 'authors') {
    if (parts[1]) {
      if (parts[2] === 'manage') return { name: 'author', slug: parts[1], manage: true };
      return { name: 'author', slug: parts[1] };
    }
    return { name: 'shelf', tab: 'authors' };
  }
  return { name: 'shelf', tab: 'library' };
}

export function routesEqual(a: AppRoute, b: AppRoute): boolean {
  if (a.name !== b.name) return false;
  switch (a.name) {
    case 'shelf':
      return b.name === 'shelf' && a.tab === b.tab;
    case 'admin':
      return b.name === 'admin' && a.tab === b.tab;
    case 'invite':
      return b.name === 'invite' && a.token === b.token;
    case 'series':
      return b.name === 'series' && a.slug === b.slug && Boolean(a.manage) === Boolean(b.manage);
    case 'collection':
      return (
        b.name === 'collection' && a.slug === b.slug && Boolean(a.manage) === Boolean(b.manage)
      );
    case 'author':
      return b.name === 'author' && a.slug === b.slug && Boolean(a.manage) === Boolean(b.manage);
    case 'book':
      return b.name === 'book' && a.slug === b.slug && Boolean(a.manage) === Boolean(b.manage);
    case 'studio':
      return b.name === 'studio' && a.slug === b.slug;
    case 'read':
      return (
        b.name === 'read' &&
        a.slug === b.slug &&
        a.file === b.file &&
        (a.mode || '') === (b.mode || '')
      );
  }
}

export function isListenHash(hash: string): boolean {
  return /^#?\/books\/[^/]+\/listen(?:\/|\?|$)/.test(hash || '');
}

export function isBookManageAudioHash(hash: string): boolean {
  const parts = splitHashSegments(hash);
  return parts[0] === 'books' && Boolean(parts[1]) && parts[2] === 'manage' && parts[3] === 'audio';
}

export function classicRedirectPath(hash: string): string | null {
  const parts = splitHashSegments(hash);
  if (parts[0] === 'manage' && parts[1] === 'library') {
    return '/';
  }
  if (parts[0] === 'books' && parts[1] && parts[2] === 'manage' && parts[3] === 'classic') {
    return `/books/${encodeURIComponent(parts[1])}/manage/audio`;
  }
  return null;
}

export function shouldHandleNavClick(e: MouseEvent): boolean {
  return !e.defaultPrevented && e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey;
}

export function handleNavLink(e: MouseEvent, fn?: () => void): void {
  if (!fn || !shouldHandleNavClick(e)) return;
  e.preventDefault();
  fn();
}
