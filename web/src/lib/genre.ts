export const UNCATEGORIZED_GENRE = '__none__';

export interface GenreOption {
  name: string;
  key: string;
  count: number;
}

const BISAC_PREFIX_RE = /^[A-Za-z]{3}\d{6}\s*/;
const BISAC_ONLY_RE = /^[A-Za-z]{3}\d{6}$/;
const DATE_ONLY_RE = /^[\d\s\-–—./c]+$/;
const TEXT_COLLATOR = new Intl.Collator(undefined, { sensitivity: 'base' });

const JUNK_GENRES = new Set([
  'genre',
  'genres',
  'audiobook',
  'audiobooks',
  'audio book',
  'audio books',
  'audiobooks on cassette',
  'ebook',
  'ebooks',
  'e-book',
  'e-books',
  'internet ebook',
  'book',
  'books',
  'general',
  'amazon.com',
  'collection',
  'unknown',
  'none',
  'n/a',
  'unclassified',
  'uncategorized',
  'misc',
  'miscellaneous',
  'other',
]);

const BROAD_GENRES = new Set([
  'fiction',
  'nonfiction',
  'non-fiction',
  'poetry',
  'drama',
  'history',
  'biography',
  'autobiography',
  'memoir',
  'philosophy',
  'essays',
  'humor',
  'science',
  'travel',
  'fantasy',
  'mystery',
  'thriller',
  'horror',
  'romance',
  'sports',
  'religion',
  'politics',
  'economics',
  'business',
  'psychology',
  'self-help',
  'cooking',
  'art',
  'music',
  'short stories',
  'juvenile fiction',
  'historical fiction',
  'science fiction',
  'literary fiction',
  'young adult',
  'classics',
]);

export function normalizeGenreKey(raw: string): string {
  return raw.trim().replace(/\s+/g, ' ').toLowerCase();
}

function isAllCapsGenre(s: string): boolean {
  const letters = s.match(/\p{L}/gu);
  if (!letters || letters.length <= 2) return false;
  return s === s.toUpperCase() && s !== s.toLowerCase();
}

function titleCaseGenre(s: string): string {
  return s.toLowerCase().replace(/(^|[\s&\-/])(\p{L})/gu, (_, pre: string, ch: string) => {
    return pre + ch.toUpperCase();
  });
}

function isJunkGenreToken(s: string): boolean {
  if (!s || Array.from(s).length < 2) return true;
  if (s.startsWith('#')) return true;
  if (BISAC_ONLY_RE.test(s) || DATE_ONLY_RE.test(s)) return true;
  return JUNK_GENRES.has(s.toLowerCase());
}

function cleanGenreSegment(raw: string): string {
  let s = raw.trim().replace(/\s+/g, ' ');
  if (!s) return '';

  const hadBisac = BISAC_PREFIX_RE.test(s);
  if (hadBisac) {
    s = s.replace(BISAC_PREFIX_RE, '').trim();
  }
  if (!s) return '';

  if (s.includes(' -- ')) {
    const parts = s
      .split(' -- ')
      .map((p) => p.trim())
      .filter((p) => p && p.toLowerCase() !== 'general');
    let picked = '';
    for (let i = parts.length - 1; i >= 0; i--) {
      if (BROAD_GENRES.has(parts[i].toLowerCase())) {
        picked = parts[i];
        break;
      }
    }
    if (!picked) {
      picked = parts.find((p) => !isJunkGenreToken(p)) || '';
    }
    s = picked;
  } else if (hadBisac || s.includes(' / ') || (s.match(/\//g)?.length ?? 0) >= 2) {
    const parts = s
      .split('/')
      .map((p) => p.trim())
      .filter((p) => p && p.toLowerCase() !== 'general' && !isJunkGenreToken(p));
    s = parts.length > 0 ? parts[parts.length - 1] : '';
  }

  s = s.trim().replace(/\s+/g, ' ');
  if (isJunkGenreToken(s)) return '';
  if (isAllCapsGenre(s)) {
    s = titleCaseGenre(s);
  }
  return s;
}

/**
 * Split a book's raw genre string into cleaned, case-insensitively deduplicated genre names.
 * Supports comma/semicolon multi-genre strings, cleans BISAC/MARC paths, and drops placeholders.
 */
export function parseGenres(raw?: string | null): string[] {
  if (!raw || !raw.trim()) return [];
  const pieces = raw.split(/[,;]/);
  const out: string[] = [];
  const seen = new Set<string>();
  for (const piece of pieces) {
    const cleaned = cleanGenreSegment(piece);
    if (!cleaned) continue;
    const key = normalizeGenreKey(cleaned);
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(cleaned);
  }
  return out;
}

export function formatGenres(genres: readonly string[]): string {
  const out: string[] = [];
  const seen = new Set<string>();
  for (const raw of genres) {
    for (const g of parseGenres(raw)) {
      const key = normalizeGenreKey(g);
      if (seen.has(key)) continue;
      seen.add(key);
      out.push(g);
    }
  }
  return out.join(', ');
}

export function bookMatchesGenre(raw: string | undefined | null, activeGenre: string): boolean {
  const want = (activeGenre || '').trim();
  if (!want) return true;
  const genres = parseGenres(raw);
  if (want === UNCATEGORIZED_GENRE) {
    return genres.length === 0;
  }
  const wantKey = normalizeGenreKey(want);
  return genres.some((g) => normalizeGenreKey(g) === wantKey);
}

function isMixedCaseGenre(s: string): boolean {
  return s !== s.toLowerCase() && s !== s.toUpperCase();
}

export function computeAvailableGenres(books: readonly { genre?: string }[]): GenreOption[] {
  const stats = new Map<string, { count: number; casings: Map<string, number> }>();
  for (const b of books) {
    const seenBook = new Set<string>();
    for (const g of parseGenres(b.genre)) {
      const key = normalizeGenreKey(g);
      if (seenBook.has(key)) continue;
      seenBook.add(key);
      let st = stats.get(key);
      if (!st) {
        st = { count: 0, casings: new Map() };
        stats.set(key, st);
      }
      st.count++;
      st.casings.set(g, (st.casings.get(g) ?? 0) + 1);
    }
  }

  const out: GenreOption[] = [];
  for (const [key, st] of stats.entries()) {
    let bestName = '';
    let bestFreq = -1;
    for (const [label, freq] of st.casings.entries()) {
      if (
        !bestName ||
        freq > bestFreq ||
        (freq === bestFreq && isMixedCaseGenre(label) && !isMixedCaseGenre(bestName)) ||
        (freq === bestFreq && isMixedCaseGenre(label) === isMixedCaseGenre(bestName) && label < bestName)
      ) {
        bestName = label;
        bestFreq = freq;
      }
    }
    out.push({ name: bestName, key, count: st.count });
  }

  out.sort((a, b) => b.count - a.count || TEXT_COLLATOR.compare(a.name, b.name));
  return out;
}

export function countUncategorizedGenreBooks(books: readonly { genre?: string }[]): number {
  let n = 0;
  for (const b of books) {
    if (parseGenres(b.genre).length === 0) n++;
  }
  return n;
}

export function resolveGenreDisplayName(
  activeGenre: string,
  availableGenres: readonly GenreOption[] = []
): string {
  const trimmed = (activeGenre || '').trim();
  if (!trimmed) return '';
  if (trimmed === UNCATEGORIZED_GENRE) return 'No genre';
  const key = normalizeGenreKey(trimmed);
  const found = availableGenres.find((g) => g.key === key);
  if (found) return found.name;
  const parsed = parseGenres(trimmed);
  return parsed[0] || trimmed;
}

export function toggleGenreInString(currentRaw: string, genreName: string): string {
  const target = parseGenres(genreName)[0] || genreName.trim();
  if (!target) return currentRaw;
  const targetKey = normalizeGenreKey(target);
  const current = parseGenres(currentRaw);
  const exists = current.some((g) => normalizeGenreKey(g) === targetKey);
  if (exists) {
    return current.filter((g) => normalizeGenreKey(g) !== targetKey).join(', ');
  }
  return [...current, target].join(', ');
}
