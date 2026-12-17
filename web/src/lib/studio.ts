import type {
  ChapterScriptView,
  JobRow,
  LexiconDoc,
  LexiconEntry,
  ProposalRow,
  SayOverride,
  ScanReport,
  ScriptSentence,
  SharedLexiconSummary,
} from './api';
import { findActiveBookJob } from './format.ts';

export type StudioTab =
  | 'unknown'
  | 'heteronyms'
  | 'numeric'
  | 'symbols'
  | 'script'
  | 'proposals'
  | 'fixes';

export type SymbolsSubTab = 'refs' | 'symbols';
export type ScriptFilterMode = 'all' | 'edited' | 'skipped';
export type ChapterScope = 'main' | 'all' | (string & {});
export type UnknownFreqMode = 'all' | '2+' | '5+';

export interface ChapterLike {
  file: string;
  title: string;
}

export const STUDIO_PAGE_SIZE = 40;

export interface PronunciationFixDraft {
  target: string;
  word: string;
  respell: string;
  say: string;
  ipa: string;
  ph: string;
  example: string;
  caseSensitive: boolean;
  note?: string;
}

export interface ProposalSummary {
  id: string;
  kind: ProposalRow['kind'];
  kindLabel: string;
  target: string;
  status: ProposalRow['status'];
  statusLabel: string;
  summary: string;
  beforeText: string;
  afterText: string;
  phonemes: string;
  example: string;
  rationale: string;
  chapterFile: string;
  canListen: boolean;
  canListenBefore: boolean;
  listenText: string;
  listenOverride?: SayOverride;
}

export interface StudioTabCounts {
  unknown: number;
  heteronyms: number;
  numeric: number;
  symbols: number;
  pendingProposals: number;
  fixes: number;
}

function isUrlToken(word: string): boolean {
  return /^https?:\/\//i.test(word) || /^www\./i.test(word);
}

export function stripContextEllipses(text: string): string {
  return (text || '').replace(/^…|…$/g, '').trim();
}

export function formatOccurrencesCount(count: number): string {
  return count === 1 ? '1 time' : `${count} times`;
}

/**
 * The server answers `{ exists: false }` when a book has never been scanned,
 * and the bare report (no `exists` key) when it has.
 */
export function hasScanReport(scan: ScanReport | null | undefined): boolean {
  return Boolean(scan) && scan?.exists !== false;
}

export function countUrlUnknowns(scan: ScanReport | null): number {
  return (scan?.unknown || []).filter((u) => isUrlToken(u.word)).length;
}

const BACKMATTER_TITLE_RE = new RegExp(
  '^(?:' +
    '(?:select(?:ed)?\\s+)?bibliograph(?:y|ies)(?:\\b.*)?' +
    '|further\\s+reading(?:\\b.*)?|works\\s+cited(?:\\b.*)?|references|sources' +
    '|(?:explanatory|textual|chapter|source|bibliographical)\\s+notes?(?:\\b.*)?' +
    '|notes?(?:\\s+(?:and\\s+references|on\\s+the\\s+text|to\\s+the\\s+text))?' +
    '|endnotes?(?:\\b.*)?|footnotes?(?:\\b.*)?' +
    '|index(?:\\s+of\\b.*)?|(?:general|subject|name)\\s+index' +
    '|glossar(?:y|ies)(?:\\s+of\\b.*)?' +
    '|appendi(?:x|ces)(?:\\b.*)?' +
    '|(?:list\\s+of\\s+)?(?:maps?|illustrations?|figures?|tables?|plates?|abbreviations?)' +
    '|copyright(?:\\s+page)?|colophon|imprint|permissions?|credits?' +
    '|acknowledg(?:e)?ments?|about\\s+the\\s+(?:author|authors|translator|publisher|book)' +
    '|(?:also|other\\s+books?|books?)\\s+by\\b.*|praise\\s+for\\b.*' +
    '|(?:table\\s+of\\s+)?contents|title\\s+page|half[\\s-]+title|cover|dedication' +
    '|timeline(?:\\s+(?:for|of)\\b.*)?|chronolog(?:y|ical\\s+table)(?:\\s+of\\b.*)?' +
    ')$',
  'i'
);

const BACKMATTER_CONT_PREV_RE =
  /(?:notes?|endnotes?|footnotes?|maps?|illustrations?|plates?|appendi(?:x|ces)|glossar(?:y|ies))/i;

function isBackmatterChapter(title: string): boolean {
  const t = (title || '').replace(/\s+/g, ' ').trim().replace(/[.:]+$/, '');
  if (!t) return false;
  if (t.startsWith('*')) return true;
  return BACKMATTER_TITLE_RE.test(t);
}

export function detectBackmatterChapters(chapters: readonly ChapterLike[]): Set<string> {
  const n = chapters.length;
  if (n === 0) return new Set();
  const flags = chapters.map((ch) => isBackmatterChapter(ch.title));
  if (n >= 6) {
    const half = Math.floor(n / 2);
    for (let i = half; i < n - 1; i++) {
      if (!flags[i] && flags[i - 1] && flags[i + 1] && BACKMATTER_CONT_PREV_RE.test(chapters[i - 1].title || '')) {
        flags[i] = true;
      }
    }
  }
  const out = new Set<string>();
  for (let i = 0; i < n; i++) {
    if (flags[i] && chapters[i].file) out.add(chapters[i].file);
  }
  if (out.size >= n) return new Set();
  return out;
}

export function defaultChapterScope(chapters: readonly ChapterLike[]): ChapterScope {
  return detectBackmatterChapters(chapters).size > 0 ? 'main' : 'all';
}

export function buildChapterScopeOptions(
  chapters: readonly ChapterLike[]
): Array<{ value: string; label: string }> {
  const backmatter = detectBackmatterChapters(chapters);
  const opts: Array<{ value: string; label: string }> = [];
  if (backmatter.size > 0) {
    const mainCount = chapters.length - backmatter.size;
    opts.push({
      value: 'main',
      label: `Main chapters (${mainCount} of ${chapters.length})`,
    });
  }
  opts.push({
    value: 'all',
    label: `All chapters (${chapters.length})`,
  });
  chapters.forEach((ch, idx) => {
    const title = (ch.title || ch.file).trim();
    opts.push({
      value: ch.file,
      label: `${idx + 1}. ${title}`,
    });
  });
  return opts;
}

export function scopeScanReport(
  scan: ScanReport | null,
  chapters: readonly ChapterLike[],
  scope: ChapterScope
): ScanReport | null {
  if (!scan || scan.exists === false || scope === 'all') return scan;

  let allowed: Set<string>;
  if (scope === 'main') {
    const backmatter = detectBackmatterChapters(chapters);
    if (backmatter.size === 0) return scan;
    allowed = new Set(chapters.map((c) => c.file).filter((f) => f && !backmatter.has(f)));
  } else {
    allowed = new Set([scope]);
  }

  const unknown: NonNullable<ScanReport['unknown']> = [];
  for (const u of scan.unknown || []) {
    const rawOccs = u.occurrences || [];
    if (rawOccs.length === 0) {
      unknown.push(u);
      continue;
    }
    const kept = rawOccs.filter((o) => allowed.has(o.chapter_file));
    if (kept.length === 0) continue;
    const count = kept.length === rawOccs.length ? Math.max(u.count, kept.length) : kept.length;
    const phSet = new Set<string>();
    for (const o of kept) {
      if (o.phonemes && o.phonemes !== '∅') phSet.add(o.phonemes);
    }
    unknown.push({
      word: u.word,
      count,
      phonemes: phSet.size > 0 ? Array.from(phSet).sort() : u.phonemes,
      occurrences: kept,
    });
  }
  unknown.sort((a, b) => b.count - a.count || a.word.localeCompare(b.word));

  const heteronyms: NonNullable<ScanReport['heteronyms']> = [];
  for (const h of scan.heteronyms || []) {
    const variants: typeof h.variants = [];
    for (const v of h.variants || []) {
      const rawOccs = v.occurrences || [];
      const kept = rawOccs.filter((o) => allowed.has(o.chapter_file));
      if (kept.length === 0) continue;
      variants.push({
        phonemes: v.phonemes,
        count: kept.length === rawOccs.length ? Math.max(v.count, kept.length) : kept.length,
        occurrences: kept,
      });
    }
    if (variants.length > 0) {
      variants.sort((a, b) => b.count - a.count);
      heteronyms.push({ word: h.word, variants });
    }
  }

  const numeric: NonNullable<ScanReport['numeric']> = [];
  for (const n of scan.numeric || []) {
    const rawOccs = n.occurrences || [];
    if (rawOccs.length === 0) {
      numeric.push(n);
      continue;
    }
    const kept = rawOccs.filter((o) => allowed.has(o.chapter_file));
    if (kept.length === 0) continue;
    const count = kept.length === rawOccs.length ? Math.max(n.count, kept.length) : kept.length;
    numeric.push({
      word: n.word,
      count,
      phonemes: kept[0]?.phonemes || n.phonemes,
      occurrences: kept,
    });
  }

  const refs = (scan.refs || []).filter((r) => allowed.has(r.chapter_file));
  const symbols = (scan.symbols || []).filter((s) => allowed.has(s.chapter_file));
  const id_issues = (scan.id_issues || []).filter((iss) => allowed.has(iss.chapter_file));

  return {
    ...scan,
    unknown,
    heteronyms,
    numeric,
    refs,
    symbols,
    id_issues,
  };
}

export function countUnknownByFreq(items: ReadonlyArray<{ count: number }>): {
  all: number;
  repeated: number;
  frequent: number;
} {
  let repeated = 0;
  let frequent = 0;
  for (const item of items) {
    if (item.count >= 2) repeated++;
    if (item.count >= 5) frequent++;
  }
  return { all: items.length, repeated, frequent };
}

export function defaultUnknownFreqMode(items: ReadonlyArray<{ count: number }>): UnknownFreqMode {
  if (items.length <= 60) return 'all';
  const counts = countUnknownByFreq(items);
  if (counts.frequent >= 10) return '5+';
  if (counts.repeated >= 10) return '2+';
  return 'all';
}

export function filterUnknownWords(
  scan: ScanReport | null,
  query: string,
  hideUrls: boolean,
  freqMode: UnknownFreqMode = 'all'
): NonNullable<ScanReport['unknown']> {
  const q = query.trim().toLowerCase();
  const minCount = freqMode === '5+' ? 5 : freqMode === '2+' ? 2 : 1;
  return (scan?.unknown || []).filter((u) => {
    if (u.count < minCount) return false;
    if (hideUrls && isUrlToken(u.word)) return false;
    if (!q) return true;
    return (
      u.word.toLowerCase().includes(q) ||
      (u.phonemes || []).some((p) => p.toLowerCase().includes(q)) ||
      (u.occurrences[0]?.context || '').toLowerCase().includes(q)
    );
  });
}

export function filterHeteronyms(
  scan: ScanReport | null,
  query: string
): NonNullable<ScanReport['heteronyms']> {
  const q = query.trim().toLowerCase();
  return (scan?.heteronyms || []).filter((h) => {
    if (!q) return true;
    return (
      h.word.toLowerCase().includes(q) ||
      (h.variants || []).some(
        (v) =>
          (v.phonemes || '').toLowerCase().includes(q) ||
          (v.occurrences || []).some((o) => (o.context || '').toLowerCase().includes(q))
      )
    );
  });
}

export function filterNumericItems(
  scan: ScanReport | null,
  query: string
): NonNullable<ScanReport['numeric']> {
  const q = query.trim().toLowerCase();
  return (scan?.numeric || []).filter((n) => {
    if (!q) return true;
    return (
      n.word.toLowerCase().includes(q) ||
      (n.phonemes || '').toLowerCase().includes(q) ||
      (n.occurrences[0]?.context || '').toLowerCase().includes(q)
    );
  });
}

export function defaultSymbolsSubTab(scan: ScanReport | null): SymbolsSubTab {
  return (scan?.refs?.length || 0) > 0 ? 'refs' : 'symbols';
}

export function filterRefsOrSymbols(
  scan: ScanReport | null,
  subTab: SymbolsSubTab,
  query: string
): NonNullable<ScanReport['refs']> {
  const source = subTab === 'refs' ? scan?.refs || [] : scan?.symbols || [];
  const q = query.trim().toLowerCase();
  if (!q) return [...source];
  return source.filter(
    (item) =>
      item.match.toLowerCase().includes(q) ||
      item.context.toLowerCase().includes(q) ||
      (item.sentence_id || '').toLowerCase().includes(q)
  );
}

export function countScriptStates(sentences: readonly ScriptSentence[]): {
  all: number;
  edited: number;
  skipped: number;
} {
  let edited = 0;
  let skipped = 0;
  for (const s of sentences) {
    if (s.skipped) skipped++;
    else if (s.modified) edited++;
  }
  return { all: sentences.length, edited, skipped };
}

export function filterScriptSentences(
  sentences: readonly ScriptSentence[],
  mode: ScriptFilterMode,
  query: string
): ScriptSentence[] {
  const q = query.trim().toLowerCase();
  return sentences.filter((s) => {
    if (mode === 'edited' && !(s.modified && !s.skipped)) return false;
    if (mode === 'skipped' && !s.skipped) return false;
    if (!q) return true;
    return (
      (s.seg_id || '').toLowerCase().includes(q) ||
      (s.script_text || '').toLowerCase().includes(q) ||
      (s.source_text || '').toLowerCase().includes(q)
    );
  });
}

export function filterLexiconEntries(
  doc: LexiconDoc | null,
  query: string
): LexiconEntry[] {
  const list = doc?.entries || [];
  const q = query.trim().toLowerCase();
  if (!q) return [...list];
  return list.filter((e) => {
    const ipaText = e.ipa ? Object.values(e.ipa).join(' ') : e.ipa_str || '';
    const phText = e.ph ? Object.values(e.ph).join(' ') : e.ph_str || '';
    return (
      e.word.toLowerCase().includes(q) ||
      (e.respell || '').toLowerCase().includes(q) ||
      (e.say || '').toLowerCase().includes(q) ||
      ipaText.toLowerCase().includes(q) ||
      phText.toLowerCase().includes(q) ||
      (e.example || '').toLowerCase().includes(q)
    );
  });
}

export function computeStudioTabCounts(
  scan: ScanReport | null,
  proposals: readonly ProposalRow[],
  lexicon: LexiconDoc | null
): StudioTabCounts {
  return {
    unknown: scan?.unknown?.length || 0,
    heteronyms: scan?.heteronyms?.length || 0,
    numeric: scan?.numeric?.length || 0,
    symbols: (scan?.refs?.length || 0) + (scan?.symbols?.length || 0),
    pendingProposals: proposals.filter((p) => p.status === 'pending').length,
    fixes: lexicon?.entries?.length || 0,
  };
}

/** A shared dictionary the book uses, in the order its config lists them. */
export interface SharedFixSource {
  name: string;
  doc: LexiconDoc;
}

/** Lowercased words with a fix for this book: its own lexicon plus the shared dictionaries it uses. */
export function fixedWordSet(
  book: LexiconDoc | null,
  shared: readonly SharedFixSource[]
): Set<string> {
  const words = new Set<string>();
  for (const doc of [book, ...shared.map((s) => s.doc)]) {
    for (const e of doc?.entries || []) words.add(e.word.toLowerCase());
  }
  return words;
}

/**
 * The fix that applies to `word` and where it is saved (`'book'` or a shared
 * dictionary name). Lexicons load in config order with the book's own last, so
 * the book wins, then later shared dictionaries over earlier ones.
 */
export function findAppliedFix(
  word: string,
  book: LexiconDoc | null,
  shared: readonly SharedFixSource[]
): { entry: LexiconEntry; target: string } | null {
  const w = word.toLowerCase();
  const own = book?.entries?.find((e) => e.word.toLowerCase() === w);
  if (own) return { entry: own, target: 'book' };
  for (let i = shared.length - 1; i >= 0; i--) {
    const hit = shared[i].doc.entries?.find((e) => e.word.toLowerCase() === w);
    if (hit) return { entry: hit, target: shared[i].name };
  }
  return null;
}

export function sliceStudioWindow<T>(
  items: readonly T[],
  expanded: boolean,
  pageSize = STUDIO_PAGE_SIZE
): { visible: T[]; hasMore: boolean; total: number } {
  const total = items.length;
  if (expanded || total <= pageSize) {
    return { visible: [...items], hasMore: false, total };
  }
  return {
    visible: items.slice(0, pageSize),
    hasMore: true,
    total,
  };
}

export function buildAppliesToOptions(
  sharedLexicons: readonly SharedLexiconSummary[]
): Array<{ value: string; label: string }> {
  return [
    { value: 'book', label: 'This book only' },
    ...sharedLexicons.map((lx) => ({
      value: lx.name,
      label: `Every book using “${lx.name}”`,
    })),
  ];
}

export function formatLexiconReplacement(
  entry: LexiconEntry,
  lang = 'b'
): { text: string; isPhonetic: boolean } {
  const ipaVal = entry.ipa?.[lang] || (entry.ipa ? Object.values(entry.ipa)[0] : '') || entry.ipa_str || '';
  const phVal = entry.ph?.[lang] || (entry.ph ? Object.values(entry.ph)[0] : '') || entry.ph_str || '';
  if (entry.say) return { text: `Say “${entry.say}”`, isPhonetic: false };
  if (entry.respell) return { text: `Sounds like ${entry.respell}`, isPhonetic: false };
  if (ipaVal) return { text: `/${ipaVal}/`, isPhonetic: true };
  if (phVal) return { text: `/${phVal}/`, isPhonetic: true };
  return { text: '', isPhonetic: false };
}

export function draftFromLexiconEntry(
  existing: LexiconEntry | undefined,
  wordFallback: string,
  exampleFallback: string,
  lang = 'b',
  target = 'book'
): PronunciationFixDraft {
  return {
    target,
    word: existing?.word || wordFallback,
    respell: existing?.respell || '',
    say: existing?.say || '',
    ipa: existing?.ipa?.[lang] || existing?.ipa_str || '',
    ph: existing?.ph?.[lang] || existing?.ph_str || '',
    example: existing?.example || stripContextEllipses(exampleFallback),
    caseSensitive: Boolean(existing?.case),
    note: existing?.note || '',
  };
}

export function validatePronunciationFixDraft(
  draft: PronunciationFixDraft
): { ok: true } | { ok: false; error: string } {
  if (!draft.word.trim()) {
    return { ok: false, error: 'Enter a word or phrase.' };
  }
  const hasPronunciation = Boolean(
    draft.respell.trim() || draft.say.trim() || draft.ipa.trim() || draft.ph.trim()
  );
  if (!hasPronunciation) {
    return {
      ok: false,
      error: 'Enter how it sounds, what to say instead, or a phonetic spelling.',
    };
  }
  return { ok: true };
}

export function buildSayOverrideFromDraft(
  draft: PronunciationFixDraft,
  lang = 'b'
): SayOverride | undefined {
  const word = draft.word.trim();
  if (!word) return undefined;
  const ipa = draft.ipa.trim();
  const ph = draft.ph.trim();
  const say = draft.say.trim();
  const respell = draft.respell.trim();
  if (!ipa && !ph && !say && !respell) return undefined;
  return {
    word,
    ...(ipa ? { ipa: { [lang]: ipa } } : {}),
    ...(ph ? { ph: { [lang]: ph } } : {}),
    ...(say ? { say } : {}),
    ...(respell ? { respell } : {}),
    case: draft.caseSensitive || undefined,
  };
}

export function buildLexiconEntryFromDraft(
  draft: PronunciationFixDraft,
  lang = 'b',
  prev?: LexiconEntry
): LexiconEntry {
  const entry: LexiconEntry = {
    word: draft.word.trim(),
    case: draft.caseSensitive || undefined,
    example: draft.example.trim() || undefined,
    note: (draft.note ?? prev?.note ?? '').trim() || undefined,
  };

  const ipa = draft.ipa.trim();
  if (ipa) {
    entry.ipa = { ...(prev?.ipa || {}), [lang]: ipa };
  } else if (prev?.ipa) {
    const rest = { ...prev.ipa };
    delete rest[lang];
    if (Object.keys(rest).length > 0) entry.ipa = rest;
  }

  const ph = draft.ph.trim();
  if (ph) {
    entry.ph = { ...(prev?.ph || {}), [lang]: ph };
  } else if (prev?.ph) {
    const rest = { ...prev.ph };
    delete rest[lang];
    if (Object.keys(rest).length > 0) entry.ph = rest;
  }

  if (draft.say.trim()) entry.say = draft.say.trim();
  if (draft.respell.trim()) entry.respell = draft.respell.trim();
  return entry;
}

export function upsertLexiconEntry(
  doc: LexiconDoc,
  draft: PronunciationFixDraft,
  lang = 'b',
  editingOriginalWord?: string
): { doc: LexiconDoc; entry: LexiconEntry } {
  const word = draft.word.trim();
  const entries = [...(doc.entries || [])];

  let idx = -1;
  if (editingOriginalWord) {
    idx = entries.findIndex((e) => e.word === editingOriginalWord);
  }
  if (idx < 0) {
    idx = entries.findIndex((e) =>
      draft.caseSensitive || e.case
        ? e.word === word
        : e.word.toLowerCase() === word.toLowerCase()
    );
  }

  const prev = idx >= 0 ? entries[idx] : undefined;
  const entry = buildLexiconEntryFromDraft(draft, lang, prev);

  if (idx >= 0) {
    entries[idx] = entry;
  } else {
    entries.push(entry);
  }

  // Renaming a fix onto a word that already has one replaces that one; two
  // entries for the same word would both be removed by a later Remove.
  const kept = entries.filter((e) => e === entry || e.word !== entry.word);

  return {
    doc: { ...doc, entries: kept },
    entry,
  };
}

export function removeLexiconEntryFromDoc(
  doc: LexiconDoc,
  word: string
): LexiconDoc {
  return {
    ...doc,
    entries: (doc.entries || []).filter((e) => e.word !== word),
  };
}

export function extractSentenceWords(text: string): string[] {
  const raw = (text || '')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/\*/g, '');
  const tokens = raw.match(/\p{L}[\p{L}'’-]{1,}/gu) || [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const t of tokens) {
    const k = t.toLowerCase();
    if (!seen.has(k)) {
      seen.add(k);
      out.push(t);
    }
  }
  return out;
}

export function collectProposalScriptChapters(proposals: readonly ProposalRow[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const p of proposals) {
    if (p.kind !== 'sentence_edit' && p.kind !== 'sentence_skip') continue;
    // An accepted edit already replaced the sentence, so the script no longer holds its "before".
    if (p.kind === 'sentence_edit' && p.status === 'accepted') continue;
    try {
      const pay = JSON.parse(p.payload_json || '{}');
      const ch = typeof pay?.chapter_file === 'string' ? pay.chapter_file.trim() : '';
      if (ch && !seen.has(ch)) {
        seen.add(ch);
        out.push(ch);
      }
    } catch {}
  }
  return out;
}

function lookupProposalSentenceText(
  chapterFile: string,
  sentenceId: string,
  scriptsByChapter?: Readonly<Record<string, ChapterScriptView | null | undefined>>
): string {
  if (!chapterFile || !sentenceId || !scriptsByChapter) return '';
  const view = scriptsByChapter[chapterFile];
  if (!view || !Array.isArray(view.sentences)) return '';
  const found = view.sentences.find((s) => s.seg_id === sentenceId);
  if (!found) return '';
  return (found.script_text || found.source_text || '').trim();
}

export function summarizeProposal(
  p: ProposalRow,
  scriptsByChapter?: Readonly<Record<string, ChapterScriptView | null | undefined>>
): ProposalSummary {
  let pay: Record<string, any> = {};
  try {
    const parsed = JSON.parse(p.payload_json || '{}');
    if (parsed && typeof parsed === 'object') pay = parsed;
  } catch {}

  const statusLabel =
    p.status === 'accepted' ? 'Accepted' : p.status === 'rejected' ? 'Rejected' : 'Pending';

  if (p.kind === 'lexicon') {
    const word = String(pay.word || p.target || '').trim();
    const ipaParts: string[] = [];
    if (pay.ipa && typeof pay.ipa === 'object') {
      for (const [k, v] of Object.entries(pay.ipa)) {
        if (v) ipaParts.push(`${k}: /${v}/`);
      }
    } else if (pay.ipa_str) {
      ipaParts.push(`/${pay.ipa_str}/`);
    }
    if (pay.ph && typeof pay.ph === 'object') {
      for (const [k, v] of Object.entries(pay.ph)) {
        if (v) ipaParts.push(`${k}: /${v}/`);
      }
    } else if (pay.ph_str) {
      ipaParts.push(`/${pay.ph_str}/`);
    }
    const phonemes = ipaParts.join(' · ');
    const spokenAfter = [
      pay.say ? `Say “${pay.say}”` : '',
      pay.respell ? `Sounds like ${pay.respell}` : '',
    ]
      .filter(Boolean)
      .join(' · ');
    const afterText = spokenAfter || phonemes || 'Updated pronunciation';
    const example = typeof pay.example === 'string' ? pay.example.trim() : '';
    const listenText = example || word;
    const listenOverride: SayOverride = {
      word: word || p.target,
      ...(pay.ipa ? { ipa: pay.ipa } : {}),
      ...(pay.ipa_str ? { ipa_str: pay.ipa_str } : {}),
      ...(pay.ph ? { ph: pay.ph } : {}),
      ...(pay.ph_str ? { ph_str: pay.ph_str } : {}),
      ...(pay.say ? { say: pay.say } : {}),
      ...(pay.respell ? { respell: pay.respell } : {}),
      case: pay.case || undefined,
    };

    return {
      id: p.id,
      kind: p.kind,
      kindLabel: 'Pronunciation',
      target: word || p.target,
      status: p.status,
      statusLabel,
      summary: `Change how “${word || p.target}” is pronounced.`,
      beforeText: word || p.target,
      afterText,
      phonemes,
      example,
      rationale: (p.rationale || '').trim(),
      chapterFile: '',
      canListen: Boolean(listenText),
      canListenBefore: Boolean(listenText),
      listenText,
      listenOverride,
    };
  }

  if (p.kind === 'sentence_edit') {
    const chapterFile = typeof pay.chapter_file === 'string' ? pay.chapter_file : '';
    const sentenceId =
      typeof pay.sentence_id === 'string' && pay.sentence_id.trim()
        ? pay.sentence_id.trim()
        : p.target;
    const payloadBefore =
      typeof pay.old_text === 'string' && pay.old_text.trim()
        ? pay.old_text.trim()
        : typeof pay.source_text === 'string' && pay.source_text.trim()
          ? pay.source_text.trim()
          : '';
    const beforeText =
      payloadBefore ||
      (p.status !== 'accepted'
        ? lookupProposalSentenceText(chapterFile, sentenceId, scriptsByChapter)
        : '');
    const afterText = typeof pay.new_text === 'string' ? pay.new_text.trim() : '';

    return {
      id: p.id,
      kind: p.kind,
      kindLabel: 'Sentence edit',
      target: p.target,
      status: p.status,
      statusLabel,
      summary: chapterFile
        ? `Rewrite sentence ${p.target} in ${chapterFile}.`
        : `Rewrite sentence ${p.target}.`,
      beforeText,
      afterText,
      phonemes: '',
      example: '',
      rationale: (p.rationale || '').trim(),
      chapterFile,
      canListen: Boolean(afterText),
      canListenBefore: false,
      listenText: afterText,
    };
  }

  const chapterFile = typeof pay.chapter_file === 'string' ? pay.chapter_file : '';
  const sentenceId =
    typeof pay.sentence_id === 'string' && pay.sentence_id.trim()
      ? pay.sentence_id.trim()
      : p.target;
  const payloadBefore =
    typeof pay.old_text === 'string' && pay.old_text.trim()
      ? pay.old_text.trim()
      : typeof pay.source_text === 'string' && pay.source_text.trim()
        ? pay.source_text.trim()
        : '';
  const beforeText =
    payloadBefore || lookupProposalSentenceText(chapterFile, sentenceId, scriptsByChapter);

  return {
    id: p.id,
    kind: p.kind,
    kindLabel: 'Skip sentence',
    target: p.target,
    status: p.status,
    statusLabel,
    summary: chapterFile
      ? `Skip sentence ${p.target} in ${chapterFile} during narration.`
      : `Skip sentence ${p.target} during narration.`,
    beforeText,
    afterText: 'Skipped in narration',
    phonemes: '',
    example: '',
    rationale: (p.rationale || '').trim(),
    chapterFile,
    canListen: false,
    canListenBefore: false,
    listenText: '',
  };
}

export function findActiveStudioJob(
  jobs: readonly JobRow[],
  slug: string,
  kind: 'scan' | 'prep_ai'
): JobRow | null {
  return findActiveBookJob(jobs, slug, [kind]);
}

export function formatBulkProposalResult(
  action: 'accept' | 'reject',
  ok: number,
  fail: number
): string {
  const verb = action === 'accept' ? 'Accepted' : 'Rejected';
  const noun = ok === 1 ? 'suggestion' : 'suggestions';
  if (fail > 0) {
    return `${verb} ${ok} ${noun}; ${fail} failed.`;
  }
  return `${verb} ${ok} ${noun}.`;
}

export interface StudioPendingRegen {
  /** Sorted, deduplicated rendered chapter indices edited via script edits/skips/restores. */
  chapterIndices: number[];
  /** True when a book-wide dictionary/lexicon change happened on a book with rendered audio. */
  bookWide: boolean;
}

export type StudioRegenPrompt =
  | {
      mode: 'chapters';
      message: string;
      primaryLabel: string;
      chapterIndices: number[];
    }
  | {
      mode: 'book-wide';
      message: string;
      regenerateAllLabel: string;
    }
  | {
      mode: 'unrendered-ready';
      message: string;
      primaryLabel: string;
    };

export function emptyPendingRegen(): StudioPendingRegen {
  return { chapterIndices: [], bookWide: false };
}

export function recordScriptChangeForRegen(
  prev: StudioPendingRegen,
  chapterFile: string,
  chapters: readonly Pick<ChapterLike & { index: number; rendered?: boolean }, 'file' | 'index' | 'rendered'>[]
): StudioPendingRegen {
  if (!chapterFile) return prev;
  const ch = chapters.find((c) => c.file === chapterFile);
  if (!ch || !ch.rendered) return prev;
  if (prev.chapterIndices.includes(ch.index)) return prev;
  const chapterIndices = [...prev.chapterIndices, ch.index].sort((a, b) => a - b);
  return { ...prev, chapterIndices };
}

export function recordLexiconChangeForRegen(
  prev: StudioPendingRegen,
  renderedChapters: number
): StudioPendingRegen {
  if (renderedChapters <= 0 || prev.bookWide) return prev;
  return { ...prev, bookWide: true };
}

export function describeStudioRegenPrompt(
  pending: StudioPendingRegen,
  opts: {
    isImported: boolean;
    renderedChapters: number;
    totalChapters: number;
    canGenerate: boolean;
    hasAnyFixSavedInSession: boolean;
    voiceName?: string;
  }
): StudioRegenPrompt | null {
  if (opts.isImported) return null;

  if (opts.renderedChapters > 0) {
    if (pending.bookWide) {
      const n = opts.totalChapters || opts.renderedChapters;
      return {
        mode: 'book-wide',
        message: 'Existing audio keeps the previous pronunciation until you regenerate.',
        regenerateAllLabel: n === 1 ? 'Regenerate 1 chapter' : `Regenerate all ${n} chapters`,
      };
    }
    if (pending.chapterIndices.length > 0) {
      const indices = pending.chapterIndices;
      if (indices.length === 1) {
        const idx = indices[0];
        return {
          mode: 'chapters',
          message: `Existing audio uses the previous script for chapter ${idx}.`,
          primaryLabel: `Regenerate chapter ${idx}`,
          chapterIndices: [...indices],
        };
      }
      const n = indices.length;
      return {
        mode: 'chapters',
        message: `Existing audio uses the previous script for ${n} chapters.`,
        primaryLabel: `Regenerate ${n} chapters`,
        chapterIndices: [...indices],
      };
    }
    return null;
  }

  if (opts.canGenerate && opts.hasAnyFixSavedInSession && opts.totalChapters > 0) {
    const cleanVoice = (opts.voiceName || '').trim();
    const n = opts.totalChapters;
    return {
      mode: 'unrendered-ready',
      message: cleanVoice
        ? `Ready to generate audio with ${cleanVoice}?`
        : 'Ready to generate audio for this book?',
      primaryLabel: n === 1 ? 'Generate 1 chapter' : `Generate ${n} chapters`,
    };
  }

  return null;
}
