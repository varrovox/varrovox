import type { AuthorSummary, BookSummary, CollectionSummary, SeriesSummary } from './api';
import type { AppRoute } from './router';

const APP_TITLE = 'Varrovox';

export interface RouteTitleContext {
  isBookManageAudio?: boolean;
  isAudioOnly?: boolean;
  entityName?: string;
}

export interface RouteEntitySources {
  books?: readonly BookSummary[];
  seriesList?: readonly SeriesSummary[];
  authorsList?: readonly AuthorSummary[];
  collectionsList?: readonly CollectionSummary[];
  loadedEntity?: { key: string; name: string } | null;
  formatBookTitle?: (book: BookSummary) => string;
}

/**
 * Stable lookup key identifying the entity displayed on the current route, or empty
 * for top-level shelf tabs that do not load a single named item.
 */
export function routeEntityKey(route: AppRoute): string {
  switch (route.name) {
    case 'book':
    case 'studio':
    case 'read':
      return route.slug ? `book:${route.slug}` : '';
    case 'series':
      return route.slug ? `series:${route.slug}` : '';
    case 'author':
      return route.slug ? `author:${route.slug}` : '';
    case 'collection':
      return route.slug ? `collection:${route.slug}` : '';
    case 'shelf':
    case 'admin':
    case 'invite':
      return '';
  }
}

/**
 * Resolve the best available display name for the entity on `route`:
 * prefers the loaded screen's authoritative title when its key matches, then falls
 * back to the summary lists held by App.svelte.
 */
export function resolveKnownEntityTitle(
  route: AppRoute,
  sources: RouteEntitySources
): string {
  const key = routeEntityKey(route);
  if (!key) return '';

  const loaded = sources.loadedEntity;
  if (loaded && loaded.key === key && loaded.name.trim()) {
    return loaded.name.trim();
  }

  switch (route.name) {
    case 'book':
    case 'studio':
    case 'read': {
      const b = sources.books?.find((item) => item.slug === route.slug);
      if (!b) return '';
      const formatted = sources.formatBookTitle ? sources.formatBookTitle(b).trim() : '';
      return formatted || b.title.trim();
    }
    case 'series': {
      const s = sources.seriesList?.find((item) => item.slug === route.slug);
      return s?.name?.trim() || '';
    }
    case 'author': {
      const a = sources.authorsList?.find((item) => item.slug === route.slug);
      return a?.name?.trim() || '';
    }
    case 'collection': {
      const c = sources.collectionsList?.find((item) => item.slug === route.slug);
      return c?.name?.trim() || '';
    }
    case 'shelf':
    case 'admin':
    case 'invite':
      return '';
  }
}

function joinAppTitle(pageLabel: string): string {
  const clean = pageLabel.trim();
  return clean ? `${clean} · ${APP_TITLE}` : APP_TITLE;
}

export function formatAuthPageTitle(
  gate: 'loading' | 'setup' | 'login' | 'recovery' | 'invite',
  invitePurpose?: 'invite' | 'reset'
): string {
  if (gate === 'setup') return joinAppTitle('Set up');
  if (gate === 'login') return joinAppTitle('Sign in');
  if (gate === 'recovery') return joinAppTitle('Account recovery');
  if (gate === 'invite') {
    return joinAppTitle(invitePurpose === 'reset' ? 'Reset password' : 'Accept invitation');
  }
  return APP_TITLE;
}

function prefixEntity(section: string, entityName?: string): string {
  const name = (entityName || '').trim();
  return name ? joinAppTitle(`${section}: ${name}`) : joinAppTitle(section);
}

/**
 * Compute `document.title` for every route:
 * - Library shelf: "Varrovox"
 * - Top-level sections: "<Section> · Varrovox"
 * - Entity pages: "<Name> · Varrovox" (falling back to "<Kind> · Varrovox")
 * - Operator/studio pages: "<Section>: <Name> · Varrovox" (falling back to "<Section> · Varrovox")
 */
export function formatPageTitle(route: AppRoute, ctx: RouteTitleContext = {}): string {
  const name = (ctx.entityName || '').trim();

  switch (route.name) {
    case 'shelf':
      if (route.tab === 'series') return joinAppTitle('Series');
      if (route.tab === 'authors') return joinAppTitle('Authors');
      if (route.tab === 'collections') return joinAppTitle('Collections');
      return APP_TITLE;

    case 'admin':
      if (route.tab === 'people') return joinAppTitle('Admin: People');
      if (route.tab === 'libraries') return joinAppTitle('Admin: Libraries');
      if (route.tab === 'organize') return joinAppTitle('Admin: Organize');
      if (route.tab === 'jobs') return joinAppTitle('Admin: Jobs');
      if (route.tab === 'system') return joinAppTitle('Admin: System');
      return joinAppTitle('Admin');

    case 'invite':
      return joinAppTitle('Accept invitation');

    case 'book':
      if (route.manage) {
        return ctx.isBookManageAudio
          ? prefixEntity('Narration and audio', name)
          : prefixEntity('Book settings', name);
      }
      return joinAppTitle(name || 'Book');

    case 'studio':
      return prefixEntity('Narration studio', name);

    case 'read':
      if (name) return joinAppTitle(name);
      return joinAppTitle(ctx.isAudioOnly ? 'Listen' : 'Read');

    case 'series':
      if (route.manage) return prefixEntity('Organize series', name);
      return joinAppTitle(name || 'Series');

    case 'author':
      if (route.manage) return prefixEntity('Edit author', name);
      return joinAppTitle(name || 'Author');

    case 'collection':
      if (route.manage) return prefixEntity('Edit collection', name);
      return joinAppTitle(name || 'Collection');
  }
}
