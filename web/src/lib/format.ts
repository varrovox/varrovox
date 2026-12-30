import type { BookSummary, JobRow } from './api/types.ts';

export type ShelfDensity = 'compact' | 'comfortable';

const DENSITY_STORAGE = 'varrovox_shelf_density_v1';

export function loadDensity(): ShelfDensity {
  try {
    if (typeof localStorage === 'undefined') return 'compact';
    const saved = localStorage.getItem(DENSITY_STORAGE);
    if (saved === 'comfortable' || saved === 'compact') return saved;
  } catch {}
  return 'compact';
}

export function saveDensity(density: ShelfDensity): void {
  try {
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(DENSITY_STORAGE, density);
    }
  } catch {}
}

export function isIOS(): boolean {
  if (typeof navigator === 'undefined') return false;
  const ua = navigator.userAgent || '';
  return (
    /iPad|iPhone|iPod/.test(ua) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  );
}

export function isIPhone(): boolean {
  if (typeof navigator === 'undefined') return false;
  return /iPhone|iPod/.test(navigator.userAgent || '');
}

export function isStandalone(): boolean {
  if (typeof window === 'undefined') return false;
  return (
    Boolean(window.matchMedia?.('(display-mode: standalone)').matches) ||
    (window.navigator as Navigator & { standalone?: boolean }).standalone === true
  );
}

export function isIMEComposing(e: KeyboardEvent): boolean {
  return e.isComposing || e.key === 'Process' || (e as { keyCode?: number }).keyCode === 229;
}

export function isImportedBook(b?: { audio_source?: string } | null): boolean {
  return b?.audio_source === 'imported';
}

export function isAudioOnlyBook(
  b?: { has_epub?: boolean; is_legacy?: boolean; audio_source?: string } | null
): boolean {
  return Boolean(b && b.has_epub === false && !b.is_legacy && b.audio_source === 'imported');
}

export function isReadyToSyncBook(
  b?: Pick<BookSummary, 'has_epub' | 'has_external_audio' | 'has_alignment'> | null
): boolean {
  return Boolean(b && b.has_epub !== false && b.has_external_audio && !b.has_alignment);
}

export function collectionKindLabel(kind?: string | null): 'Universe' | 'Catalog' | 'Collection' {
  if (kind === 'universe') return 'Universe';
  if (kind === 'catalog') return 'Catalog';
  return 'Collection';
}

export function fmtDuration(ms: number): string {
  if (!ms || ms <= 0) return '0m';
  const totalSec = Math.round(ms / 1000);
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  const s = totalSec % 60;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

export function fmtDurationCompact(ms: number | null | undefined): string {
  if (!ms || !Number.isFinite(ms) || ms <= 0) return '';
  const totalSec = Math.round(ms / 1000);
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  const s = totalSec % 60;
  if (h > 0) return m > 0 ? `${h}h ${m}m` : `${h}h`;
  if (m > 0) return s > 0 ? `${m}m ${s}s` : `${m}m`;
  return `${s}s`;
}

export function fmtClock(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return '0:00';
  const total = Math.floor(sec);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n: number) => String(n).padStart(2, '0');
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`;
}

export function fmtClockMs(ms: number, round = false): string {
  if (!Number.isFinite(ms) || ms <= 0) return '0:00';
  const total = round ? Math.round(ms / 1000) : Math.floor(ms / 1000);
  return fmtClock(total);
}

export function fmtBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  const kb = bytes / 1024;
  if (kb < 1024) return `${kb.toFixed(kb < 10 ? 1 : 0)} KB`;
  const mb = kb / 1024;
  if (mb < 1024) return `${mb.toFixed(mb < 10 ? 1 : 0)} MB`;
  const gb = mb / 1024;
  return `${gb.toFixed(2)} GB`;
}

function formatShortCalendarDate(ts: number, nowMs: number): string {
  const d = new Date(ts);
  const sameYear = d.getFullYear() === new Date(nowMs).getFullYear();
  return d.toLocaleDateString(
    undefined,
    sameYear
      ? { month: 'short', day: 'numeric' }
      : { month: 'short', day: 'numeric', year: 'numeric' }
  );
}

export function fmtRelativeTime(iso: string, nowMs = Date.now()): string {
  if (!iso) return '';
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return '';
  const diffSec = Math.max(0, Math.round((nowMs - ts) / 1000));
  if (diffSec < 60) return 'Just now';
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay === 1) return 'Yesterday';
  if (diffDay < 7) return `${diffDay}d ago`;
  return formatShortCalendarDate(ts, nowMs);
}

export function fmtRelativeTimeInline(iso: string, nowMs = Date.now()): string {
  const rel = fmtRelativeTime(iso, nowMs);
  if (rel === 'Just now' || rel === 'Yesterday') return rel.toLowerCase();
  return rel;
}

export function fmtFinishedRelative(iso?: string, nowMs = Date.now()): string {
  if (!iso) return '';
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return '';
  const diffSec = Math.max(0, Math.round((nowMs - ts) / 1000));
  if (diffSec < 60) return 'just now';
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay === 1) return 'yesterday';
  if (diffDay < 7) return `${diffDay} days ago`;
  return `on ${formatShortCalendarDate(ts, nowMs)}`;
}

export function fmtSeq(n?: number): string {
  if (!n || !Number.isFinite(n) || n <= 0) return '';
  return String(Number(n.toFixed(2)));
}

/**
 * Strict series book number parser shared across Book settings and Series order:
 * empty -> 0 (unnumbered), "2", "2.5", "2,5" or "2." -> number, anything else -> null.
 */
export function parseSequenceDraft(raw: string): number | null {
  const s = (raw || '').trim();
  if (!s) return 0;
  return /^\d{1,4}([.,]\d{0,2})?$/.test(s) ? Number(s.replace(',', '.')) : null;
}

export function normalizeTags(tags?: readonly string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of tags || []) {
    const t = raw.trim().toLowerCase();
    if (!t || seen.has(t)) continue;
    seen.add(t);
    out.push(t);
  }
  return out;
}

export function sameStringList(a?: readonly string[], b?: readonly string[]): boolean {
  const la = [...(a || [])].sort();
  const lb = [...(b || [])].sort();
  if (la.length !== lb.length) return false;
  for (let i = 0; i < la.length; i++) {
    if (la[i] !== lb[i]) return false;
  }
  return true;
}

export function findActiveBookJob(
  jobs: readonly JobRow[],
  slug: string,
  kinds: readonly string[]
): JobRow | null {
  let queued: JobRow | null = null;
  for (const j of jobs) {
    if (j.book_slug !== slug) continue;
    if (!kinds.includes(j.kind)) continue;
    if (j.status === 'running') return j;
    if (j.status === 'queued' && !queued) queued = j;
  }
  return queued;
}

const LEADING_ARTICLE_RE = /^(?:the|a|an)\s+/i;

function normalizeTitleCompare(s?: string | null): string {
  return (s || '')
    .trim()
    .toLowerCase()
    .replace(LEADING_ARTICLE_RE, '')
    .replace(/\s+/g, ' ')
    .trim();
}

// Well-formed Roman numerals 1..39 only so words like "Mid", "Mix", "Civil" never match.
const ROMAN_1_TO_39 = '(?:x{1,3}(?:ix|iv|v?i{0,3})|ix|iv|v?i{1,3}|v)';
const NUMBER_WORD = `(?:\\d+(?:\\.\\d+)?|${ROMAN_1_TO_39}|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|first|second|third|fourth|fifth)`;

const LABELLED_PART_RE = new RegExp(
  `^(?:` +
    `(?:book|volume|vol|part|pt|episode|ep|installment|chapter|act|season|number|no)\\s+${NUMBER_WORD}` +
    `|(?:vol|pt|ep|no)\\.\\s*${NUMBER_WORD}` +
    `|#\\s*(?:\\d+(?:\\.\\d+)?|${ROMAN_1_TO_39})` +
    `|(?:\\d+(?:st|nd|rd|th)?|first|second|third|fourth|fifth)\\s+(?:book|volume|vol\\.?|part|edition)` +
  `)$`,
  'i'
);

const BARE_PART_NUMBER_RE = new RegExp(
  `^(?:${ROMAN_1_TO_39}|\\d{1,3}(?:\\.\\d+)?)$`,
  'i'
);

const UNNUMBERED_DESCRIPTOR_RE =
  /^(?:(?:a|an|the)\s+)?(?:novel|novella|memoir|biography|autobiography|history|story|stories|short stories|essays|poems|anthology|omnibus|trilogy|duology|quartet|saga|chronicle|chronicles|collection|companion|guide|reader|edition|revised edition|expanded edition|unabridged|audiobook)$/i;

const TRAILING_GROUP_RE = /^(.+?)\s*(\(([^()]+)\)|\[([^\[\]]+)\])$/;
const TRAILING_SERIES_SEQ_RE = new RegExp(
  `(?:[,;:\\-–—]\\s*|\\s+)(?:` +
    `(?:(?:book|volume|vol|part|pt|episode|ep|installment|no|number)\\s+|(?:vol|pt|ep|no)\\.\\s*|#\\s*)${NUMBER_WORD}` +
    `|(?:\\d+(?:st|nd|rd|th)|first|second|third|fourth|fifth)\\s+(?:book|volume|vol\\.?|part)` +
    `|\\d+(?:\\.\\d+)?` +
  `)$`,
  'i'
);

const SERIES_SEP_AT_RE = /^(?:\s*:\s+|\s+[·—–-]\s+)/;
const SUBTITLE_SEP_AT_RE = /^(?:\s*:\s+|\s+[·—]\s+)/;
const SMALL_VOLUME_NUMBER_RE = new RegExp(`^(?:${ROMAN_1_TO_39}|\\d{1,2}(?:\\.\\d)?)$`, 'i');

function isNumberedPart(text: string): boolean {
  const cleaned = text.trim();
  return Boolean(cleaned) && (LABELLED_PART_RE.test(cleaned) || BARE_PART_NUMBER_RE.test(cleaned));
}

function isUnnumberedDescriptor(text: string): boolean {
  const cleaned = text.trim();
  return Boolean(cleaned) && UNNUMBERED_DESCRIPTOR_RE.test(cleaned);
}

function isNonStandaloneRemainder(text: string): boolean {
  return isNumberedPart(text) || isUnnumberedDescriptor(text);
}

function isDescriptorMain(text: string): boolean {
  const cleaned = text.trim();
  return Boolean(cleaned) && (LABELLED_PART_RE.test(cleaned) || isUnnumberedDescriptor(cleaned));
}

function findSeparatorsOutsideBrackets(
  text: string,
  sepAtRe: RegExp
): Array<{ index: number; end: number }> {
  const out: Array<{ index: number; end: number }> = [];
  let parenDepth = 0;
  let bracketDepth = 0;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (ch === '(') {
      parenDepth++;
      continue;
    }
    if (ch === ')') {
      if (parenDepth > 0) parenDepth--;
      continue;
    }
    if (ch === '[') {
      bracketDepth++;
      continue;
    }
    if (ch === ']') {
      if (bracketDepth > 0) bracketDepth--;
      continue;
    }
    if (parenDepth === 0 && bracketDepth === 0 && i > 0) {
      const m = text.slice(i).match(sepAtRe);
      if (m) {
        out.push({ index: i, end: i + m[0].length });
        i += m[0].length - 1;
      }
    }
  }
  return out;
}

function seriesPrefixCandidates(seriesName?: string | null): string[] {
  const raw = (seriesName || '').trim();
  const fullNorm = normalizeTitleCompare(raw);
  if (!fullNorm) return [];
  const candidates = [raw];
  const seps = findSeparatorsOutsideBrackets(raw, SERIES_SEP_AT_RE);
  if (seps.length > 0) {
    const first = raw.slice(0, seps[0].index).trim();
    if (first && normalizeTitleCompare(first) !== fullNorm) {
      candidates.push(first);
    }
  }
  return candidates;
}

function matchesSeriesOrFirstSegment(candidate: string, seriesName?: string | null): boolean {
  const candNorm = normalizeTitleCompare(candidate);
  if (!candNorm) return false;
  for (const s of seriesPrefixCandidates(seriesName)) {
    if (normalizeTitleCompare(s) === candNorm) return true;
  }
  return false;
}

function matchLeadingCandidateWithSeparator(
  text: string,
  candidate: string
): { matchedPrefix: string; rest: string } | null {
  const candNorm = normalizeTitleCompare(candidate);
  if (!candNorm) return null;
  for (const sep of findSeparatorsOutsideBrackets(text, SERIES_SEP_AT_RE)) {
    const before = text.slice(0, sep.index).trim();
    const after = text.slice(sep.end).trim();
    if (before && after && normalizeTitleCompare(before) === candNorm) {
      return { matchedPrefix: before, rest: after };
    }
  }
  return null;
}

function isSeriesTrailingGroup(groupText: string, seriesName?: string | null): boolean {
  const trimmed = groupText.trim();
  if (!trimmed || !normalizeTitleCompare(seriesName)) return false;
  if (matchesSeriesOrFirstSegment(trimmed, seriesName)) return true;
  const stripped = trimmed.replace(TRAILING_SERIES_SEQ_RE, '').replace(/[,;:\-–—]+$/, '').trim();
  if (stripped && matchesSeriesOrFirstSegment(stripped, seriesName)) return true;
  for (const cand of seriesPrefixCandidates(seriesName)) {
    if (matchLeadingCandidateWithSeparator(trimmed, cand)) return true;
  }
  return false;
}

function peelTrailingTitleGroups(
  rawTitle: string,
  seriesName?: string | null
): { text: string; trailingSub: string; trailingRaw: string } {
  let working = (rawTitle || '').trim();
  let trailingSub = '';
  let trailingRaw = '';

  while (working) {
    const m = working.match(TRAILING_GROUP_RE);
    if (!m) break;
    const base = m[1].trim();
    const rawGroup = (m[2] ?? '').trim();
    const inner = (m[3] ?? m[4] ?? '').trim();
    if (!base || !inner) break;

    if (isSeriesTrailingGroup(inner, seriesName)) {
      if (isDescriptorMain(base)) break;
      working = base;
      continue;
    }

    if (isNumberedPart(inner)) {
      break;
    }

    if (!trailingSub) {
      if (isDescriptorMain(base)) break;
      trailingSub = inner;
      trailingRaw = rawGroup;
      working = base;
      continue;
    }

    break;
  }

  return { text: working, trailingSub, trailingRaw };
}

function stripLeadingSeriesPrefix(
  text: string,
  seriesName?: string | null,
  explicitSubtitle = ''
): { text: string; blockedSplit?: { main: string; sub: string } } {
  const working = (text || '').trim();
  const seriesNorm = normalizeTitleCompare(seriesName);
  if (!working || !seriesNorm) return { text: working };

  if (normalizeTitleCompare(working) === seriesNorm) {
    return { text: working };
  }

  const explicitNorm = normalizeTitleCompare(explicitSubtitle);
  for (const cand of seriesPrefixCandidates(seriesName)) {
    const m = matchLeadingCandidateWithSeparator(working, cand);
    if (!m) continue;
    const blocked =
      (Boolean(explicitNorm) && normalizeTitleCompare(m.rest) === explicitNorm) ||
      isNonStandaloneRemainder(m.rest);
    if (blocked) {
      return { text: working, blockedSplit: { main: m.matchedPrefix, sub: m.rest } };
    }
    return { text: m.rest };
  }

  return { text: working };
}

function splitSubtitleOutsideBrackets(text: string): { main: string; sub: string } | null {
  const working = (text || '').trim();
  if (!working) return null;
  for (const sep of findSeparatorsOutsideBrackets(working, SUBTITLE_SEP_AT_RE)) {
    const before = working.slice(0, sep.index).trim();
    const after = working.slice(sep.end).trim();
    if (before && after) {
      return { main: before, sub: after };
    }
  }
  return null;
}

export function splitDisplayTitle(
  rawTitle?: string | null,
  explicitSubtitle = '',
  seriesName?: string | null
): { main: string; sub: string } {
  const trimmed = (rawTitle || '').trim();
  const explicit = (explicitSubtitle || '').trim();
  if (!trimmed) return { main: '', sub: explicit };

  const { text: afterTrailing, trailingSub, trailingRaw } = peelTrailingTitleGroups(
    trimmed,
    seriesName
  );

  const seriesNorm = normalizeTitleCompare(seriesName);
  if (seriesNorm && normalizeTitleCompare(afterTrailing) === seriesNorm) {
    return { main: afterTrailing, sub: explicit || trailingSub };
  }

  const step2 = stripLeadingSeriesPrefix(afterTrailing, seriesName, explicit);
  if (step2.blockedSplit) {
    const blockedSub = trailingRaw
      ? `${step2.blockedSplit.sub} ${trailingRaw}`
      : step2.blockedSplit.sub;
    return {
      main: step2.blockedSplit.main,
      sub: explicit || blockedSub,
    };
  }

  const split = splitSubtitleOutsideBrackets(step2.text);
  if (split && !isDescriptorMain(split.main) && !SMALL_VOLUME_NUMBER_RE.test(split.main.trim())) {
    const splitSub = trailingRaw ? `${split.sub} ${trailingRaw}` : split.sub;
    return {
      main: split.main,
      sub: explicit || splitSub,
    };
  }

  return {
    main: step2.text,
    sub: explicit || trailingSub,
  };
}

export function displayBookTitle(
  rawTitle?: string | null,
  explicitSubtitle = '',
  seriesName?: string | null
): string {
  return splitDisplayTitle(rawTitle, explicitSubtitle, seriesName).main;
}
