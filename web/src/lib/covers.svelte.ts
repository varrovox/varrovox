import { untrack } from 'svelte';
import { bookCoverUrl, type BookSummary } from './api';
import { offline } from './offline.svelte';

type CoverBookLike = Pick<BookSummary, 'slug' | 'cover_path' | 'updated_at'>;

class CoverStore {
  offlineUrls = $state<Record<string, string>>({});
  private failedRemote = $state<Record<string, string>>({});
  private failedExternal = $state<Record<string, string>>({});
  private failedOffline = new Set<string>();
  private pending = new Set<string>();

  constructor() {
    if (typeof window !== 'undefined') {
      $effect.root(() => {
        $effect(() => {
          const saved = offline.savedBooks;
          const isOffline = offline.isOffline;
          untrack(() => {
            this.pruneRemoved(saved);
            if (isOffline) {
              for (const [slug, info] of Object.entries(saved)) {
                if (info?.has_cover) this.loadOffline(slug);
              }
            }
          });
        });
      });
    }
  }

  private pruneRemoved(saved: Record<string, { has_cover?: boolean } | undefined>) {
    let nextUrls: Record<string, string> | null = null;
    for (const [slug, url] of Object.entries(this.offlineUrls)) {
      if (!saved[slug]?.has_cover) {
        URL.revokeObjectURL(url);
        if (!nextUrls) nextUrls = { ...this.offlineUrls };
        delete nextUrls[slug];
        this.failedOffline.delete(slug);
      }
    }
    if (nextUrls) {
      this.offlineUrls = nextUrls;
    }
    for (const slug of Array.from(this.failedOffline)) {
      if (!saved[slug]?.has_cover) {
        this.failedOffline.delete(slug);
      }
    }
  }

  isCompleteOffline(slug: string): boolean {
    return offline.savedBooks[slug]?.status === 'complete';
  }

  forBook(book: CoverBookLike | null | undefined): string | null {
    if (!book?.slug) return null;
    if (this.offlineUrls[book.slug]) return this.offlineUrls[book.slug];
    if (offline.isOffline) return null;
    if (!book.cover_path) return null;
    const url = bookCoverUrl(book.slug, book.updated_at, book.cover_path);
    const failed = this.failedRemote[book.slug];
    if (failed === '*' || failed === url) return null;
    return url;
  }

  forSlug(
    slug: string | undefined,
    booksBySlug?: ReadonlyMap<string, CoverBookLike>
  ): string | null {
    if (!slug) return null;
    const book = booksBySlug?.get(slug);
    if (book) return this.forBook(book);
    if (this.offlineUrls[slug]) return this.offlineUrls[slug];
    if (offline.isOffline) return null;
    const url = bookCoverUrl(slug);
    const failed = this.failedRemote[slug];
    if (failed === '*' || failed === url) return null;
    return url;
  }

  forExternalUrl(key: string, url: string | null | undefined): string | null {
    if (!url || !key) return null;
    if (this.failedExternal[key] === url) return null;
    return url;
  }

  markExternalFailed(key: string, url?: string | null): void {
    if (!key) return;
    const val = url || '*';
    if (this.failedExternal[key] === val) return;
    this.failedExternal = { ...this.failedExternal, [key]: val };
  }

  markFailed(slug: string, failedSrc?: string | null): void {
    if (!slug) return;
    const activeBlob = this.offlineUrls[slug];
    if (activeBlob && (!failedSrc || failedSrc === activeBlob)) {
      URL.revokeObjectURL(activeBlob);
      const next = { ...this.offlineUrls };
      delete next[slug];
      this.offlineUrls = next;
      this.failedOffline.add(slug);
      return;
    }
    const val = failedSrc || '*';
    if (this.failedRemote[slug] !== val) {
      this.failedRemote = { ...this.failedRemote, [slug]: val };
    }
    if (offline.savedBooks[slug]?.has_cover) {
      this.loadOffline(slug);
    }
  }

  ensureOffline(slugs: string | Iterable<string>, opts?: { eager?: boolean }): void {
    const list = typeof slugs === 'string' ? [slugs] : slugs;
    const eager = Boolean(opts?.eager);
    for (const slug of list) {
      if (!slug) continue;
      if (!offline.savedBooks[slug]?.has_cover) continue;
      if (!eager && !offline.isOffline && !this.failedRemote[slug]) continue;
      this.loadOffline(slug);
    }
  }

  private loadOffline(slug: string): void {
    if (this.offlineUrls[slug] || this.pending.has(slug) || this.failedOffline.has(slug)) return;
    if (!offline.savedBooks[slug]?.has_cover) return;
    this.pending.add(slug);
    offline
      .getCoverBlob(slug)
      .then((blob) => {
        if (!offline.savedBooks[slug]?.has_cover) return;
        if (!blob) {
          this.failedOffline.add(slug);
          return;
        }
        if (this.offlineUrls[slug]) return;
        this.offlineUrls = { ...this.offlineUrls, [slug]: URL.createObjectURL(blob) };
      })
      .catch(() => {
        this.failedOffline.add(slug);
      })
      .finally(() => {
        this.pending.delete(slug);
      });
  }

  invalidate(slug?: string): void {
    if (!slug) {
      this.failedOffline.clear();
      if (Object.keys(this.failedRemote).length > 0) {
        this.failedRemote = {};
      }
      return;
    }
    const existing = this.offlineUrls[slug];
    if (existing) {
      URL.revokeObjectURL(existing);
      const next = { ...this.offlineUrls };
      delete next[slug];
      this.offlineUrls = next;
    }
    this.failedOffline.delete(slug);
    if (slug in this.failedRemote) {
      const next = { ...this.failedRemote };
      delete next[slug];
      this.failedRemote = next;
    }
  }

  clearExternalFailed(): void {
    if (Object.keys(this.failedExternal).length > 0) {
      this.failedExternal = {};
    }
  }
}

export const covers = new CoverStore();
