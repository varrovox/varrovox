import type {
  BookConfig,
  BookDetail,
  BookSummary,
  ChapterStatus,
  JobRow,
  PauseConfig,
  VoiceOption,
} from './api';

function sameList(a?: readonly string[], b?: readonly string[]): boolean {
  const la = [...(a || [])].sort();
  const lb = [...(b || [])].sort();
  if (la.length !== lb.length) return false;
  for (let i = 0; i < la.length; i++) {
    if (la[i] !== lb[i]) return false;
  }
  return true;
}

export type PauseKey = keyof PauseConfig;

export interface PauseFieldSpec {
  key: PauseKey;
  label: string;
}

export const PAUSE_FIELDS: readonly PauseFieldSpec[] = [
  { key: 'heading', label: 'Heading' },
  { key: 'subheading', label: 'Subhead' },
  { key: 'paragraph', label: 'Paragraph' },
  { key: 'section', label: 'Section' },
  { key: 'chapter_start', label: 'Chapter start' },
  { key: 'chapter_end', label: 'Chapter end' },
];

export const DEFAULT_PAUSES: PauseConfig = {
  heading: 1.0,
  subheading: 0.8,
  paragraph: 0.5,
  section: 1.4,
  chapter_start: 0.5,
  chapter_end: 2.0,
};

export const DEFAULT_VOICE_SAMPLE_TEXT =
  'The rain drummed lightly on the tall library windows as she turned the page, listening to the quiet crackle of the fire.';

export interface NarrationDraft {
  voice: string;
  lang: string;
  speed: number;
  lexicons: string[];
  pauses: Record<PauseKey, string>;
}

export interface NarrationSettingsPatch {
  voice?: string;
  lang?: string;
  speed?: number;
  lexicons?: string[];
  pauses?: PauseConfig;
}

export type NarrationDraftErrors = Partial<Record<PauseKey, string>>;

export type AudioPairingMode = 'none' | 'add-audio' | 'add-epub' | 'paired-unsynced' | 'paired-synced';

export interface ManageAudioState {
  isImported: boolean;
  hasEPUB: boolean;
  isAudioOnly: boolean;
  isLegacy: boolean;
  isExternal: boolean;
  needsExtract: boolean;
  hasExternalAudio: boolean;
  isReadyToSync: boolean;
  isZeroCopySynced: boolean;
  totalChapters: number;
  renderedChapters: number;
  unrenderedCount: number;
  statusSentence: string;
  canPrepare: boolean;
  canGenerate: boolean;
  canGenerateMissing: boolean;
  generateMissingLabel: string;
  canGenerateAgain: boolean;
  canSyncFromStatus: boolean;
  showChapters: boolean;
  canChooseChapters: boolean;
  showVoice: boolean;
  showPacing: boolean;
  showStudio: boolean;
  pairingMode: AudioPairingMode;
  pairingCanLinkLibrary: boolean;
  pairingNeedsReplaceConfirm: boolean;
  pairingCanSync: boolean;
  pairingCanRealign: boolean;
  pairingCanUnlink: boolean;
  pairingCanReplaceAudio: boolean;
  pairingCanRevertToTTS: boolean;
}

export interface VoiceAccentGroup {
  lang: string;
  label: string;
  voices: VoiceOption[];
}

function isImportedObj(b?: { audio_source?: string } | null): boolean {
  return b?.audio_source === 'imported';
}

function isAudioOnlyObj(
  b?: { has_epub?: boolean; is_legacy?: boolean; audio_source?: string } | null
): boolean {
  return Boolean(b && b.has_epub === false && !b.is_legacy && b.audio_source === 'imported');
}

function clampSpeed(raw: unknown): number {
  const n = Number(raw);
  if (!Number.isFinite(n) || n <= 0) return 1.0;
  const clamped = Math.min(2.0, Math.max(0.5, n));
  return Math.round(clamped * 100) / 100;
}

function normalizeLexicons(list?: readonly string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of list || []) {
    const s = raw.trim();
    if (!s || seen.has(s)) continue;
    seen.add(s);
    out.push(s);
  }
  return out;
}

/**
 * The pauses a book is narrated with. A book whose settings file has no pauses comes back from
 * the server as all zeros, and the narration worker then uses its own defaults for each one, so
 * all zeros means "not set" and reads as the defaults here too.
 */
export function effectivePauses(cfg: Pick<BookConfig, 'pauses'>): PauseConfig {
  const p = cfg.pauses;
  const unset = !p || PAUSE_FIELDS.every(({ key }) => !p[key]);
  const src = unset ? DEFAULT_PAUSES : p;
  const out = { ...DEFAULT_PAUSES };
  for (const { key } of PAUSE_FIELDS) out[key] = pauseNum(src, key);
  return out;
}

function pauseNum(pauses: Partial<PauseConfig> | undefined, key: PauseKey): number {
  const raw = pauses?.[key];
  if (typeof raw === 'number' && Number.isFinite(raw) && raw >= 0) {
    return raw;
  }
  return DEFAULT_PAUSES[key];
}

export function formatPauseValue(n: number): string {
  if (!Number.isFinite(n) || n < 0) return '0';
  return String(Number(n.toFixed(2)));
}

export function formatSpeedLabel(speed: number): string {
  const s = clampSpeed(speed);
  const txt = Number.isInteger(s) ? `${s}.0` : String(Number(s.toFixed(2)));
  return `${txt}×`;
}

/**
 * Match `#/books/:slug/manage/audio` (with optional trailing slash).
 */
export function isBookManageAudioHash(hash: string): boolean {
  const raw = (hash || '').replace(/^#/, '') || '/';
  const qIdx = raw.indexOf('?');
  const pathOnly = (qIdx >= 0 ? raw.slice(0, qIdx) : raw) || '/';
  const parts = pathOnly
    .split('/')
    .filter(Boolean)
    .map((p) => {
      try {
        return decodeURIComponent(p);
      } catch {
        return p;
      }
    });
  return parts[0] === 'books' && Boolean(parts[1]) && parts[2] === 'manage' && parts[3] === 'audio';
}

/**
 * Derive all Narration & audio section visibility, state sentences, and actions
 * from a BookDetail using the exact classic BookDetail.svelte conditions.
 */
export function computeManageAudioState(detail: BookDetail): ManageAudioState {
  const sum = detail.summary;
  const cfg = detail.config;
  const chapters = detail.chapters || [];

  const isImported = isImportedObj(sum) || isImportedObj(cfg);
  const hasEPUB = sum.has_epub !== false && !sum.is_legacy;
  const isAudioOnly = isAudioOnlyObj(sum);
  const isLegacy = Boolean(sum.is_legacy);
  const isExternal = sum.origin === 'external';
  const needsExtract = Boolean(sum.has_epub && sum.epub_extracted === false);
  const hasExternalAudio = Boolean(sum.has_external_audio || (detail.external_audio_tracks || 0) > 0);
  const isReadyToSync = Boolean(hasEPUB && hasExternalAudio && !sum.has_alignment);
  const isZeroCopySynced = Boolean(hasEPUB && detail.zero_copy_aligned && sum.has_alignment);

  const totalChapters = chapters.length;
  const renderedChapters = sum.rendered_chapters || 0;
  const unrenderedCount = chapters.filter((c) => !c.rendered).length;

  let statusSentence: string;
  if (isAudioOnly) {
    statusSentence = 'Audiobook only. There is no text to sync.';
  } else if (isReadyToSync) {
    statusSentence = 'Paired with an audiobook. Not synced yet.';
  } else if (isImported && hasEPUB) {
    statusSentence = sum.has_alignment
      ? 'Paired with an audiobook and synced to the text.'
      : 'Paired with an audiobook. Not synced yet.';
  } else if (needsExtract) {
    statusSentence = 'No audio yet.';
  } else if (totalChapters === 0 || renderedChapters === 0) {
    statusSentence = 'No audio yet.';
  } else if (unrenderedCount > 0) {
    statusSentence = `${renderedChapters} of ${totalChapters} chapters have audio.`;
  } else {
    statusSentence =
      totalChapters === 1
        ? '1 chapter has audio.'
        : `All ${totalChapters} chapters have audio.`;
  }

  const canPrepare = false;
  const canGenerate = Boolean(!isImported && hasEPUB && (needsExtract || totalChapters > 0));
  const canGenerateMissing = canGenerate && (needsExtract || unrenderedCount > 0);
  const generateMissingLabel = needsExtract
    ? 'Generate audio'
    : unrenderedCount === 1
      ? 'Generate audio for 1 chapter'
      : `Generate audio for ${unrenderedCount} chapters`;
  const canGenerateAgain = canGenerate && !needsExtract && unrenderedCount === 0;
  const canSyncFromStatus = isReadyToSync;

  let pairingMode: AudioPairingMode = 'none';
  if (isAudioOnly) {
    pairingMode = 'add-epub';
  } else if (!isImported && hasEPUB) {
    pairingMode = 'add-audio';
  } else if (isImported && hasEPUB) {
    pairingMode = isReadyToSync ? 'paired-unsynced' : 'paired-synced';
  }

  return {
    isImported,
    hasEPUB,
    isAudioOnly,
    isLegacy,
    isExternal,
    needsExtract,
    hasExternalAudio,
    isReadyToSync,
    isZeroCopySynced,
    totalChapters,
    renderedChapters,
    unrenderedCount,
    statusSentence,
    canPrepare,
    canGenerate,
    canGenerateMissing,
    generateMissingLabel,
    canGenerateAgain,
    canSyncFromStatus,
    showChapters: totalChapters > 0,
    canChooseChapters: Boolean(!isImported && hasEPUB && !needsExtract && totalChapters > 0),
    showVoice: !isImported,
    showPacing: !isImported,
    showStudio: !isImported && hasEPUB,
    pairingMode,
    pairingCanLinkLibrary:
      pairingMode === 'add-audio' || (pairingMode === 'add-epub' && isExternal),
    pairingNeedsReplaceConfirm: pairingMode === 'add-audio' && renderedChapters > 0,
    pairingCanSync: pairingMode === 'paired-unsynced',
    pairingCanRealign: pairingMode === 'paired-synced',
    pairingCanUnlink:
      (pairingMode === 'paired-unsynced' || pairingMode === 'paired-synced') && hasExternalAudio,
    pairingCanReplaceAudio: pairingMode === 'paired-synced' && !hasExternalAudio,
    pairingCanRevertToTTS: pairingMode === 'paired-synced' && !hasExternalAudio,
  };
}

/**
 * Plain-word state text for a single chapter row on the Narration and audio page.
 */
export function formatChapterAudioState(
  ch: Pick<ChapterStatus, 'rendered' | 'match_pct'>,
  isImported: boolean,
  hasEPUB: boolean
): string {
  if (!ch.rendered) return 'No audio';
  if (
    isImported &&
    hasEPUB &&
    typeof ch.match_pct === 'number' &&
    ch.match_pct > 0 &&
    ch.match_pct < 80
  ) {
    return `Check sync, ${Math.round(ch.match_pct)}% matched`;
  }
  return 'Audio';
}

/**
 * Short, plain-language summary of a book's narration/audio state for list rows
 * (BookSheet and Book settings).
 */
export function summarizeBookAudioRow(
  detail: BookDetail,
  voices: readonly VoiceOption[] = []
): string {
  const state = computeManageAudioState(detail);
  if (state.isAudioOnly) return 'Audiobook only';
  if (state.isReadyToSync) return 'Paired · Not synced yet';
  if (state.isImported && state.hasEPUB) {
    return detail.summary.has_alignment ? 'Paired · Synced' : 'Paired · Not synced yet';
  }

  const voiceId = (detail.config?.voice || detail.summary?.voice || '').trim();
  const lang = (detail.config?.lang || detail.summary?.lang || 'b').trim() || 'b';
  const voiceName = voiceId
    ? voiceDisplayName(inferVoiceOption(voiceId, voices, lang))
    : '';
  const withVoice = (base: string) => (voiceName ? `${base} · ${voiceName}` : base);

  if (state.needsExtract || state.totalChapters === 0 || state.renderedChapters === 0) {
    return withVoice('No audio yet');
  }
  if (state.unrenderedCount > 0) {
    return withVoice(`${state.renderedChapters} of ${state.totalChapters} chapters`);
  }
  const chText =
    state.totalChapters === 1 ? '1 chapter' : `All ${state.totalChapters} chapters`;
  return withVoice(chText);
}

/**
 * Short subtitle for Narration studio entry rows, surfacing scan unknowns when present.
 */
export function summarizeStudioRow(detail: BookDetail): string {
  const unknowns = detail.summary.scan_unknowns || 0;
  if (detail.summary.has_scan && unknowns > 0) {
    return `Pronunciation and script · ${unknowns} unknown ${unknowns === 1 ? 'word' : 'words'}`;
  }
  return 'Pronunciation, dictionary and script';
}

/**
 * Primary Generate CTA label naming the active voice so the user knows what will narrate.
 */
export function formatGenerateMissingLabel(
  unrenderedCount: number,
  voiceName = '',
  isPartial = false,
  needsExtract = false
): string {
  const cleanVoice = voiceName.trim();
  if (needsExtract || unrenderedCount <= 0) {
    return cleanVoice ? `Generate with ${cleanVoice}` : 'Generate audio';
  }
  const chNoun = unrenderedCount === 1 ? 'chapter' : 'chapters';
  if (isPartial) {
    return cleanVoice
      ? `Generate ${unrenderedCount} remaining ${chNoun} with ${cleanVoice}`
      : `Generate ${unrenderedCount} remaining ${chNoun}`;
  }
  return cleanVoice
    ? `Generate ${unrenderedCount} ${chNoun} with ${cleanVoice}`
    : `Generate audio for ${unrenderedCount} ${chNoun}`;
}

/**
 * True when an unrendered TTS book is in first-time setup (no active job running),
 * so Narration and audio guides Voice -> Studio -> Generate instead of Generate first.
 */
export function isFirstTimeNarrationSetup(
  state: ManageAudioState,
  activeJob: JobRow | null
): boolean {
  return Boolean(!activeJob && state.canGenerate && state.renderedChapters === 0);
}

export const CHAPTER_UNIFORM_COLLAPSE_MIN = 7;

/**
 * Collapse the chapter list by default when a book is long (>40 chapters) OR when
 * every chapter shares the exact same audio state (e.g. 24 identical "No audio" rows),
 * while keeping partial renders and low-match sync warnings expanded for scanning.
 */
export function shouldCollapseAudioChapters(
  chapters: readonly Pick<ChapterStatus, 'rendered' | 'match_pct'>[],
  isImported: boolean,
  hasEPUB: boolean,
  longThreshold = 40
): boolean {
  if (chapters.length === 0) return false;
  if (chapters.length > longThreshold) return true;
  if (chapters.length < CHAPTER_UNIFORM_COLLAPSE_MIN) return false;
  const first = formatChapterAudioState(chapters[0], isImported, hasEPUB);
  for (let i = 1; i < chapters.length; i++) {
    if (formatChapterAudioState(chapters[i], isImported, hasEPUB) !== first) {
      return false;
    }
  }
  return true;
}

/**
 * Find the active (running or queued) render, align, or extract job for a book slug.
 */
export function findActiveAudioJob(jobs: readonly JobRow[], slug: string): JobRow | null {
  let queued: JobRow | null = null;
  for (const j of jobs) {
    if (j.book_slug !== slug) continue;
    if (j.kind !== 'render' && j.kind !== 'align' && j.kind !== 'extract') continue;
    if (j.status === 'running') return j;
    if (j.status === 'queued' && !queued) queued = j;
  }
  return queued;
}

/**
 * Parse a pause input string strictly (non-negative seconds up to 30, max 2 decimal places).
 * Empty, negative, or non-numeric strings return null so junk is refused instead of saved as 0.
 */
export function parsePauseDraft(raw: string): number | null {
  const s = (raw || '').trim();
  if (!s) return null;
  if (!/^\d{1,2}([.,]\d{0,2})?$/.test(s)) return null;
  const n = Number(s.replace(',', '.'));
  if (!Number.isFinite(n) || n < 0 || n > 30) return null;
  return Math.round(n * 100) / 100;
}

export function draftFromNarrationConfig(cfg: BookConfig): NarrationDraft {
  const p = effectivePauses(cfg);
  return {
    voice: cfg.voice || '',
    lang: cfg.lang || 'b',
    speed: clampSpeed(cfg.speed),
    lexicons: normalizeLexicons(cfg.lexicons || []),
    pauses: {
      heading: formatPauseValue(pauseNum(p, 'heading')),
      subheading: formatPauseValue(pauseNum(p, 'subheading')),
      paragraph: formatPauseValue(pauseNum(p, 'paragraph')),
      section: formatPauseValue(pauseNum(p, 'section')),
      chapter_start: formatPauseValue(pauseNum(p, 'chapter_start')),
      chapter_end: formatPauseValue(pauseNum(p, 'chapter_end')),
    },
  };
}

/**
 * Validate narration draft fields; untouched fields matching `saved` are never flagged.
 */
export function validateNarrationDraft(
  draft: NarrationDraft,
  saved?: BookConfig
): NarrationDraftErrors {
  const errors: NarrationDraftErrors = {};
  const was = saved ? draftFromNarrationConfig(saved) : null;
  const parsed: Partial<Record<PauseKey, number>> = {};

  for (const { key } of PAUSE_FIELDS) {
    const text = (draft.pauses[key] || '').trim();
    const untouched = was !== null && text === was.pauses[key];
    if (untouched) {
      parsed[key] = saved ? effectivePauses(saved)[key] : DEFAULT_PAUSES[key];
      continue;
    }
    const val = parsePauseDraft(draft.pauses[key]);
    if (val === null) {
      errors[key] = 'Enter seconds, like 0.5';
    } else {
      parsed[key] = val;
    }
  }

  // Go server ignores an all-zero PauseConfig struct (`*patch.Pauses != (PauseConfig{})`).
  if (Object.keys(errors).length === 0) {
    const allZero = PAUSE_FIELDS.every(({ key }) => (parsed[key] ?? 0) === 0);
    if (allZero) {
      const firstTouched =
        PAUSE_FIELDS.find(({ key }) => !was || (draft.pauses[key] || '').trim() !== was.pauses[key])
          ?.key ?? 'heading';
      errors[firstTouched] = 'At least one pause must be above 0';
    }
  }

  return errors;
}

/**
 * Rebase a narration draft onto a newer saved BookConfig, preserving touched fields
 * and adopting server changes on untouched fields.
 */
export function rebaseNarrationDraft(
  draft: NarrationDraft,
  prev: BookConfig,
  next: BookConfig
): NarrationDraft {
  const was = draftFromNarrationConfig(prev);
  const now = draftFromNarrationConfig(next);

  const pauses = { ...now.pauses };
  for (const { key } of PAUSE_FIELDS) {
    const curText = draft.pauses[key] || '';
    if (curText.trim() !== was.pauses[key].trim()) {
      pauses[key] = curText;
    } else if (was.pauses[key] === now.pauses[key]) {
      pauses[key] = curText;
    }
  }

  return {
    voice: draft.voice !== was.voice ? draft.voice : now.voice,
    lang: draft.lang !== was.lang ? draft.lang : now.lang,
    speed: Math.abs(clampSpeed(draft.speed) - was.speed) > 0.005 ? clampSpeed(draft.speed) : now.speed,
    lexicons: sameList(normalizeLexicons(draft.lexicons), was.lexicons)
      ? now.lexicons
      : [...draft.lexicons],
    pauses,
  };
}

/**
 * Build a minimal PATCH body containing ONLY changed narration keys (voice, lang, speed,
 * lexicons, pauses). Never emits any details or chapter keys.
 */
export function buildNarrationSettingsPatch(
  saved: BookConfig,
  draft: NarrationDraft
): NarrationSettingsPatch {
  const patch: NarrationSettingsPatch = {};

  const savedVoice = (saved.voice || '').trim();
  const nextVoice = (draft.voice || '').trim();
  if (nextVoice && nextVoice !== savedVoice) {
    patch.voice = nextVoice;
  }

  const savedLang = (saved.lang || '').trim();
  const nextLang = (draft.lang || '').trim();
  if (nextLang && nextLang !== savedLang) {
    patch.lang = nextLang;
  }

  const savedSpeed = clampSpeed(saved.speed);
  const nextSpeed = clampSpeed(draft.speed);
  if (Math.abs(nextSpeed - savedSpeed) > 0.005) {
    patch.speed = nextSpeed;
  }

  const savedLex = normalizeLexicons(saved.lexicons || []);
  const nextLex = normalizeLexicons(draft.lexicons || []);
  if (!sameList(nextLex, savedLex)) {
    patch.lexicons = nextLex;
  }

  const wasPauses = draftFromNarrationConfig(saved).pauses;
  const savedPauses = effectivePauses(saved);
  const nextPauses: PauseConfig = { ...savedPauses };
  let pauseChanged = false;
  for (const { key } of PAUSE_FIELDS) {
    const savedVal = savedPauses[key];
    const text = (draft.pauses[key] || '').trim();
    if (text === wasPauses[key]) continue;
    const parsed = parsePauseDraft(text);
    if (parsed === null) continue;
    nextPauses[key] = parsed;
    if (Math.abs(parsed - savedVal) > 0.005) {
      pauseChanged = true;
    }
  }
  const allZero = PAUSE_FIELDS.every(({ key }) => nextPauses[key] === 0);
  if (pauseChanged && !allZero) {
    patch.pauses = nextPauses;
  }

  return patch;
}

export function isNarrationSettingsDirty(saved: BookConfig, draft: NarrationDraft): boolean {
  return (
    Object.keys(buildNarrationSettingsPatch(saved, draft)).length > 0 ||
    Object.keys(validateNarrationDraft(draft, saved)).length > 0
  );
}

/**
 * True when voice, accent, or speed changed between two saved configs.
 */
export function hasVoiceOrSpeedChanged(prev: BookConfig, next: BookConfig): boolean {
  return (
    (prev.voice || '').trim() !== (next.voice || '').trim() ||
    (prev.lang || '').trim() !== (next.lang || '').trim() ||
    Math.abs(clampSpeed(prev.speed) - clampSpeed(next.speed)) > 0.005
  );
}

/**
 * True when any Pronunciation & pacing setting differs from defaults so the
 * Disclosure starts open when the book uses custom pacing or dictionaries.
 */
export function hasNonDefaultPacing(
  cfg: BookConfig,
  voices: readonly VoiceOption[] = []
): boolean {
  if (Math.abs(clampSpeed(cfg.speed) - 1.0) > 0.005) return true;
  if (normalizeLexicons(cfg.lexicons || []).length > 0) return true;

  const voice = voices.find((v) => v.id === cfg.voice);
  const expectedLang = voice?.lang || (cfg.voice?.startsWith('a') ? 'a' : 'b');
  if ((cfg.lang || expectedLang) !== expectedLang) return true;

  for (const { key } of PAUSE_FIELDS) {
    if (Math.abs(effectivePauses(cfg)[key] - DEFAULT_PAUSES[key]) > 0.005) {
      return true;
    }
  }
  return false;
}

export function accentLabel(lang: string): string {
  if (lang === 'b') return 'British';
  if (lang === 'a') return 'American';
  return lang ? lang.toUpperCase() : 'Other';
}

export function inferVoiceOption(
  id: string,
  voices: readonly VoiceOption[],
  fallbackLang = 'b'
): VoiceOption {
  const existing = voices.find((v) => v.id === id);
  if (existing) return existing;
  const prefix = id.slice(0, 2).toLowerCase();
  const lang = prefix.startsWith('a') ? 'a' : prefix.startsWith('b') ? 'b' : fallbackLang || 'b';
  const gender = prefix.endsWith('f') ? 'female' : prefix.endsWith('m') ? 'male' : '';
  return {
    id,
    name: id,
    label: id,
    lang,
    gender,
  };
}

export function voiceDisplayName(v: VoiceOption): string {
  if (v.name) return v.name;
  const paren = (v.label || '').indexOf(' (');
  return paren > 0 ? v.label.slice(0, paren) : v.label || v.id;
}

export function voiceGender(v: VoiceOption): string {
  if (v.gender) return v.gender;
  const low = (v.label || '').toLowerCase();
  if (low.includes('female')) return 'female';
  if (low.includes('male')) return 'male';
  const prefix = v.id.slice(0, 2).toLowerCase();
  if (prefix.endsWith('f')) return 'female';
  if (prefix.endsWith('m')) return 'male';
  return '';
}

/**
 * Group voice options by accent (`lang`) for `<optgroup>` rendering.
 * Preserves server order of accents and includes an unknown `currentVoice` so `<select>` never drops it.
 */
export function groupVoicesByAccent(
  voices: readonly VoiceOption[],
  currentVoice = '',
  currentLang = 'b'
): VoiceAccentGroup[] {
  const list = [...voices];
  if (currentVoice && !list.some((v) => v.id === currentVoice)) {
    list.unshift(inferVoiceOption(currentVoice, voices, currentLang));
  }
  const byLang = new Map<string, VoiceOption[]>();
  for (const v of list) {
    const lang = (v.lang || '').trim();
    const arr = byLang.get(lang);
    if (arr) arr.push(v);
    else byLang.set(lang, [v]);
  }
  const groups: VoiceAccentGroup[] = [];
  for (const [lang, items] of byLang.entries()) {
    groups.push({
      lang,
      label: accentLabel(lang),
      voices: items,
    });
  }
  return groups;
}

/**
 * Filter candidate library books for linking (matching BookDetail.svelte:648-685).
 */
export function filterLinkCandidates(
  allBooks: readonly BookSummary[],
  currentSlug: string,
  mode: 'add-audio' | 'add-epub',
  query: string
): BookSummary[] {
  const eligible =
    mode === 'add-epub'
      ? allBooks.filter(
          (b) =>
            b.slug !== currentSlug &&
            b.has_epub !== false &&
            !b.is_legacy &&
            !b.has_external_audio &&
            b.audio_source !== 'imported'
        )
      : allBooks.filter(
          (b) => b.slug !== currentSlug && b.origin === 'external' && isAudioOnlyObj(b)
        );

  const q = (query || '').trim().toLowerCase();
  const filtered = q
    ? eligible.filter(
        (b) =>
          b.title.toLowerCase().includes(q) ||
          (b.author || '').toLowerCase().includes(q) ||
          (b.series || '').toLowerCase().includes(q)
      )
    : eligible;
  return filtered.slice(0, 25);
}
