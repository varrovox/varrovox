import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import type { BookConfig, BookDetail, BookSummary, ChapterStatus, JobRow, VoiceOption } from '../src/lib/api.ts';
import {
  buildNarrationSettingsPatch,
  computeManageAudioState,
  DEFAULT_PAUSES,
  draftFromNarrationConfig,
  filterLinkCandidates,
  findActiveAudioJob,
  formatChapterAudioState,
  formatGenerateMissingLabel,
  formatSpeedLabel,
  groupVoicesByAccent,
  hasNonDefaultPacing,
  hasVoiceOrSpeedChanged,
  isBookManageAudioHash,
  isFirstTimeNarrationSetup,
  isNarrationSettingsDirty,
  parsePauseDraft,
  rebaseNarrationDraft,
  shouldCollapseAudioChapters,
  summarizeBookAudioRow,
  summarizeStudioRow,
  validateNarrationDraft,
} from '../src/lib/manageAudio.ts';

function makeConfig(overrides: Partial<BookConfig> = {}): BookConfig {
  return {
    title: 'Unsouled',
    subtitle: '',
    author: 'Will Wight',
    series: 'Cradle',
    series_index: 1,
    narrator: '',
    audio_source: 'tts',
    year: 2016,
    genre: 'Fantasy',
    language: 'en',
    isbn: '',
    identifiers: [],
    description: '',
    cover: '',
    voice: 'bm_lewis',
    lang: 'b',
    speed: 1.0,
    lexicons: [],
    tags: [],
    pauses: { ...DEFAULT_PAUSES },
    chapters: [],
    ...overrides,
  };
}

function makeChapters(count: number, renderedCount: number, matchPct?: number): ChapterStatus[] {
  return Array.from({ length: count }, (_, i) => ({
    index: i + 1,
    title: `Chapter ${i + 1}`,
    file: `${String(i + 1).padStart(2, '0')}-ch.md`,
    stem: `${String(i + 1).padStart(2, '0')}-ch`,
    enabled: true,
    rendered: i < renderedCount,
    duration_ms: i < renderedCount ? 120_000 : 0,
    segments: 10,
    ...(typeof matchPct === 'number' && i < renderedCount ? { match_pct: matchPct } : {}),
  }));
}

function makeDetail(
  summaryOverrides: Partial<BookSummary> = {},
  configOverrides: Partial<BookConfig> = {},
  detailOverrides: Partial<BookDetail> = {}
): BookDetail {
  const chapters = detailOverrides.chapters ?? makeChapters(4, summaryOverrides.rendered_chapters ?? 0);
  return {
    summary: {
      slug: 'test-book',
      title: 'Test Book',
      subtitle: '',
      author: 'Author',
      audio_source: 'tts',
      origin: 'managed',
      year: 2020,
      genre: '',
      isbn: '',
      voice: 'bm_lewis',
      lang: 'b',
      speed: 1.0,
      cover_path: '',
      has_epub: true,
      epub_extracted: true,
      has_external_audio: false,
      is_legacy: false,
      has_scan: false,
      has_alignment: false,
      has_m4b: false,
      has_readaloud: false,
      chapter_count: chapters.length,
      rendered_chapters: chapters.filter((c) => c.rendered).length,
      total_duration_ms: 0,
      scan_unknowns: 0,
      tags: [],
      added_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
      ...summaryOverrides,
    },
    config: makeConfig(configOverrides),
    chapters,
    ...detailOverrides,
  };
}

const SAMPLE_VOICES: VoiceOption[] = [
  { id: 'bm_lewis', name: 'Lewis', label: 'Lewis (British Male)', lang: 'b', gender: 'male' },
  { id: 'bf_emma', name: 'Emma', label: 'Emma (British Female)', lang: 'b', gender: 'female' },
  { id: 'am_michael', name: 'Michael', label: 'Michael (American Male)', lang: 'a', gender: 'male' },
  { id: 'af_heart', name: 'Heart', label: 'Heart (American Female)', lang: 'a', gender: 'female' },
];

describe('isBookManageAudioHash', () => {
  it('matches only /books/:slug/manage/audio', () => {
    assert.equal(isBookManageAudioHash('#/books/unsouled/manage/audio'), true);
    assert.equal(isBookManageAudioHash('#/books/unsouled/manage/audio/'), true);
    assert.equal(isBookManageAudioHash('#/books/unsouled/manage/audio?x=1'), true);
    assert.equal(isBookManageAudioHash('#/books/unsouled/manage'), false);
    assert.equal(isBookManageAudioHash('#/books/unsouled/manage/classic'), false);
    assert.equal(isBookManageAudioHash('#/books/unsouled'), false);
  });
});

describe('computeManageAudioState per book kind', () => {
  it('ebook with no audio', () => {
    const s = computeManageAudioState(makeDetail({ rendered_chapters: 0 }, {}, { chapters: makeChapters(12, 0) }));
    assert.equal(s.statusSentence, 'No audio yet.');
    assert.equal(s.canGenerateMissing, true);
    assert.equal(s.generateMissingLabel, 'Generate audio for 12 chapters');
    assert.equal(s.canGenerateAgain, false);
    assert.equal(s.showChapters, true);
    assert.equal(s.canChooseChapters, true);
    assert.equal(s.showVoice, true);
    assert.equal(s.showPacing, true);
    assert.equal(s.showStudio, true);
    assert.equal(s.pairingMode, 'add-audio');
    assert.equal(s.pairingNeedsReplaceConfirm, false);
  });

  it('partly generated ebook', () => {
    const s = computeManageAudioState(
      makeDetail({ rendered_chapters: 6, has_alignment: true }, {}, { chapters: makeChapters(24, 6) })
    );
    assert.equal(s.statusSentence, '6 of 24 chapters have audio.');
    assert.equal(s.canGenerateMissing, true);
    assert.equal(s.generateMissingLabel, 'Generate audio for 18 chapters');
    assert.equal(s.canGenerateAgain, false);
    assert.equal(s.pairingMode, 'add-audio');
    assert.equal(s.pairingNeedsReplaceConfirm, true);
  });

  it('fully generated ebook', () => {
    const s = computeManageAudioState(
      makeDetail({ rendered_chapters: 24, has_alignment: true }, {}, { chapters: makeChapters(24, 24) })
    );
    assert.equal(s.statusSentence, 'All 24 chapters have audio.');
    assert.equal(s.canGenerateMissing, false);
    assert.equal(s.canGenerateAgain, true);
    assert.equal(s.canChooseChapters, true);
    assert.equal(s.showVoice, true);
    assert.equal(s.pairingNeedsReplaceConfirm, true);
  });

  it('paired and synced uploaded audiobook', () => {
    const s = computeManageAudioState(
      makeDetail(
        { audio_source: 'imported', has_epub: true, has_alignment: true, rendered_chapters: 10 },
        { audio_source: 'imported' },
        { chapters: makeChapters(10, 10, 94) }
      )
    );
    assert.equal(s.statusSentence, 'Paired with an audiobook and synced to the text.');
    assert.equal(s.canGenerate, false);
    assert.equal(s.canChooseChapters, false);
    assert.equal(s.showChapters, true);
    assert.equal(s.showVoice, false);
    assert.equal(s.showPacing, false);
    assert.equal(s.showStudio, false);
    assert.equal(s.pairingMode, 'paired-synced');
    assert.equal(s.pairingCanRealign, true);
    assert.equal(s.pairingCanReplaceAudio, true);
    assert.equal(s.pairingCanRevertToTTS, true);
    assert.equal(s.pairingCanUnlink, false);
  });

  it('paired external audiobook, synced (zero-copy)', () => {
    const s = computeManageAudioState(
      makeDetail(
        {
          origin: 'external',
          audio_source: 'imported',
          has_epub: true,
          has_external_audio: true,
          has_alignment: true,
          rendered_chapters: 8,
        },
        { audio_source: 'imported' },
        { zero_copy_aligned: true, external_audio_tracks: 2, chapters: makeChapters(8, 8, 92) }
      )
    );
    assert.equal(s.statusSentence, 'Paired with an audiobook and synced to the text.');
    assert.equal(s.isZeroCopySynced, true);
    assert.equal(s.pairingMode, 'paired-synced');
    assert.equal(s.pairingCanRealign, true);
    assert.equal(s.pairingCanUnlink, true);
    assert.equal(s.pairingCanReplaceAudio, false);
    assert.equal(s.pairingCanRevertToTTS, false);
  });

  it('paired external audiobook, not synced yet', () => {
    const s = computeManageAudioState(
      makeDetail(
        {
          origin: 'external',
          audio_source: 'imported',
          has_epub: true,
          has_external_audio: true,
          has_alignment: false,
          rendered_chapters: 0,
        },
        { audio_source: 'imported' },
        { external_audio_tracks: 1, chapters: makeChapters(5, 0) }
      )
    );
    assert.equal(s.statusSentence, 'Paired with an audiobook. Not synced yet.');
    assert.equal(s.isReadyToSync, true);
    assert.equal(s.canSyncFromStatus, true);
    assert.equal(s.pairingMode, 'paired-unsynced');
    assert.equal(s.pairingCanSync, true);
    assert.equal(s.pairingCanUnlink, true);
    assert.equal(s.pairingCanRealign, false);
    assert.equal(s.showVoice, false);
  });

  it('audio-only book (external vs managed)', () => {
    const ext = computeManageAudioState(
      makeDetail(
        {
          origin: 'external',
          audio_source: 'imported',
          has_epub: false,
          has_external_audio: true,
          has_alignment: true,
          rendered_chapters: 5,
        },
        { audio_source: 'imported' },
        { chapters: makeChapters(5, 5) }
      )
    );
    assert.equal(ext.statusSentence, 'Audiobook only. There is no text to sync.');
    assert.equal(ext.isAudioOnly, true);
    assert.equal(ext.showVoice, false);
    assert.equal(ext.showPacing, false);
    assert.equal(ext.showStudio, false);
    assert.equal(ext.pairingMode, 'add-epub');
    assert.equal(ext.pairingCanLinkLibrary, true);

    const managed = computeManageAudioState(
      makeDetail(
        {
          origin: 'managed',
          audio_source: 'imported',
          has_epub: false,
          has_alignment: true,
          rendered_chapters: 5,
        },
        { audio_source: 'imported' },
        { chapters: makeChapters(5, 5) }
      )
    );
    assert.equal(managed.pairingMode, 'add-epub');
    assert.equal(managed.pairingCanLinkLibrary, false);
  });

  it('legacy book', () => {
    const s = computeManageAudioState(
      makeDetail(
        { is_legacy: true, has_epub: false, rendered_chapters: 4 },
        {},
        { chapters: makeChapters(4, 4) }
      )
    );
    assert.equal(s.statusSentence, 'All 4 chapters have audio.');
    assert.equal(s.canGenerate, false);
    assert.equal(s.canChooseChapters, false);
    assert.equal(s.showChapters, true);
    assert.equal(s.showVoice, true);
    assert.equal(s.showPacing, true);
    assert.equal(s.showStudio, false);
    assert.equal(s.pairingMode, 'none');
  });

  it('external library EPUB without text prepared can generate directly without a manual prepare step', () => {
    const s = computeManageAudioState(
      makeDetail(
        { origin: 'external', has_epub: true, epub_extracted: false, rendered_chapters: 0 },
        {},
        { chapters: [] }
      )
    );
    assert.equal(s.statusSentence, 'No audio yet.');
    assert.equal(s.canPrepare, false);
    assert.equal(s.canGenerate, true);
    assert.equal(s.canGenerateMissing, true);
    assert.equal(s.canChooseChapters, false);
    assert.equal(s.showChapters, false);
    assert.equal(s.showVoice, true);
    assert.equal(s.showPacing, true);
    assert.equal(s.showStudio, true);
    assert.equal(s.pairingMode, 'add-audio');
  });

  it('external library EPUB with text prepared', () => {
    const s = computeManageAudioState(
      makeDetail(
        { origin: 'external', has_epub: true, epub_extracted: true, rendered_chapters: 0 },
        {},
        { chapters: makeChapters(8, 0) }
      )
    );
    assert.equal(s.statusSentence, 'No audio yet.');
    assert.equal(s.canPrepare, false);
    assert.equal(s.canGenerateMissing, true);
    assert.equal(s.showChapters, true);
  });
});

describe('formatChapterAudioState & findActiveAudioJob', () => {
  it('formats chapter state in plain words with sync warning under 80%', () => {
    assert.equal(formatChapterAudioState({ rendered: false }, false, true), 'No audio');
    assert.equal(formatChapterAudioState({ rendered: true }, false, true), 'Audio');
    assert.equal(formatChapterAudioState({ rendered: true, match_pct: 72.4 }, true, true), 'Check sync, 72% matched');
    assert.equal(formatChapterAudioState({ rendered: true, match_pct: 80 }, true, true), 'Audio');
    assert.equal(formatChapterAudioState({ rendered: true, match_pct: 60 }, false, true), 'Audio');
  });

  it('finds active render, align, or extract job and prefers running over queued', () => {
    const jobs: JobRow[] = [
      { id: 'j1', book_slug: 'b', kind: 'package', status: 'running', progress_pct: 50, progress_msg: '', result_json: '', error: '', params_json: '', created_at: '', started_at: '', finished_at: '' },
      { id: 'j2', book_slug: 'b', kind: 'render', status: 'queued', progress_pct: 0, progress_msg: 'Queued', result_json: '', error: '', params_json: '', created_at: '', started_at: '', finished_at: '' },
      { id: 'j3', book_slug: 'b', kind: 'align', status: 'running', progress_pct: 42, progress_msg: 'Aligning', result_json: '', error: '', params_json: '', created_at: '', started_at: '', finished_at: '' },
      { id: 'j4', book_slug: 'other', kind: 'render', status: 'running', progress_pct: 10, progress_msg: '', result_json: '', error: '', params_json: '', created_at: '', started_at: '', finished_at: '' },
    ];
    assert.equal(findActiveAudioJob(jobs, 'b')?.id, 'j3');
    assert.equal(findActiveAudioJob([jobs[0], jobs[1]], 'b')?.id, 'j2');
    assert.equal(findActiveAudioJob([jobs[0]], 'b'), null);
  });
});

describe('narration draft, validation, rebase, and minimal patch', () => {
  it('unchanged draft returns {}', () => {
    const saved = makeConfig();
    const draft = draftFromNarrationConfig(saved);
    assert.deepEqual(buildNarrationSettingsPatch(saved, draft), {});
    assert.equal(isNarrationSettingsDirty(saved, draft), false);
  });

  it('changing voice sends voice and its new lang and nothing else', () => {
    const saved = makeConfig({ voice: 'bm_lewis', lang: 'b' });
    const draft = draftFromNarrationConfig(saved);
    draft.voice = 'am_michael';
    draft.lang = 'a';
    const patch = buildNarrationSettingsPatch(saved, draft);
    assert.deepEqual(patch, { voice: 'am_michael', lang: 'a' });
  });

  it('toggling one dictionary sends lexicons only', () => {
    const saved = makeConfig({ lexicons: ['fantasy', 'scifi'] });
    const draft = draftFromNarrationConfig(saved);
    // Reordering alone is not dirty
    draft.lexicons = ['scifi', 'fantasy'];
    assert.deepEqual(buildNarrationSettingsPatch(saved, draft), {});

    draft.lexicons = ['fantasy'];
    assert.deepEqual(buildNarrationSettingsPatch(saved, draft), { lexicons: ['fantasy'] });
  });

  it('changing one pause sends full pauses object only', () => {
    const saved = makeConfig();
    const draft = draftFromNarrationConfig(saved);
    draft.pauses.paragraph = '0.75';
    const patch = buildNarrationSettingsPatch(saved, draft);
    assert.deepEqual(patch, {
      pauses: {
        ...DEFAULT_PAUSES,
        paragraph: 0.75,
      },
    });
    assert.deepEqual(Object.keys(patch), ['pauses']);
  });

  it('refuses junk pauses with inline errors and never saves them as 0', () => {
    assert.equal(parsePauseDraft('0.5'), 0.5);
    assert.equal(parsePauseDraft('1,25'), 1.25);
    assert.equal(parsePauseDraft('2.'), 2);
    assert.equal(parsePauseDraft(''), null);
    assert.equal(parsePauseDraft('-0.5'), null);
    assert.equal(parsePauseDraft('abc'), null);
    assert.equal(parsePauseDraft('99'), null);

    const saved = makeConfig();
    const draft = draftFromNarrationConfig(saved);
    draft.pauses.heading = 'nope';
    const errs = validateNarrationDraft(draft, saved);
    assert.ok(errs.heading);
    assert.equal(isNarrationSettingsDirty(saved, draft), true);
    assert.deepEqual(buildNarrationSettingsPatch(saved, draft), {});
  });

  it('untouched odd saved pause does not block saving voice', () => {
    const saved = makeConfig({ pauses: { ...DEFAULT_PAUSES, heading: 45 } });
    const draft = draftFromNarrationConfig(saved);
    draft.voice = 'bf_emma';
    assert.deepEqual(validateNarrationDraft(draft, saved), {});
    assert.deepEqual(buildNarrationSettingsPatch(saved, draft), { voice: 'bf_emma' });
  });

  it('a book saved with no pauses reads as the defaults, opens clean, and keeps the others when one is edited', () => {
    const zero = { heading: 0, subheading: 0, paragraph: 0, section: 0, chapter_start: 0, chapter_end: 0 };
    const saved = makeConfig({ pauses: zero });
    const draft = draftFromNarrationConfig(saved);
    assert.equal(draft.pauses.section, '1.4');
    assert.deepEqual(validateNarrationDraft(draft, saved), {});
    assert.equal(isNarrationSettingsDirty(saved, draft), false);
    assert.deepEqual(buildNarrationSettingsPatch(saved, { ...draft, voice: 'bf_emma' }), { voice: 'bf_emma' });
    const edited = { ...draft, pauses: { ...draft.pauses, paragraph: '0.7' } };
    assert.deepEqual(buildNarrationSettingsPatch(saved, edited), {
      pauses: { ...DEFAULT_PAUSES, paragraph: 0.7 },
    });
  });

  it('refuses setting all six pauses to 0 (server ignores all-zero PauseConfig)', () => {
    const saved = makeConfig();
    const draft = draftFromNarrationConfig(saved);
    draft.pauses = {
      heading: '0',
      subheading: '0',
      paragraph: '0',
      section: '0',
      chapter_start: '0',
      chapter_end: '0',
    };
    const errs = validateNarrationDraft(draft, saved);
    assert.ok(Object.keys(errs).length > 0);
    assert.deepEqual(buildNarrationSettingsPatch(saved, draft), {});
  });

  it('never emits any details or chapter keys in narration patch', () => {
    const saved = makeConfig();
    const draft = draftFromNarrationConfig(saved);
    draft.voice = 'af_heart';
    draft.lang = 'a';
    draft.speed = 1.15;
    draft.lexicons = ['names'];
    draft.pauses.chapter_end = '2.5';
    const patch = buildNarrationSettingsPatch(saved, draft);
    const forbidden = ['title', 'author', 'narrator', 'series', 'series_index', 'year', 'genre', 'isbn', 'tags', 'chapters', 'description', 'cover'];
    for (const k of forbidden) {
      assert.equal(k in patch, false, `Unexpected key ${k} in narration patch`);
    }
  });

  it('rebases narration draft across reloads without losing edits or overwriting server changes', () => {
    const prev = makeConfig({ voice: 'bm_lewis', lang: 'b', speed: 1.0, lexicons: ['a'] });
    const draft = draftFromNarrationConfig(prev);
    draft.speed = 1.1; // user touched speed
    const next = makeConfig({ voice: 'bf_emma', lang: 'b', speed: 1.0, lexicons: ['a', 'b'] });
    const rebased = rebaseNarrationDraft(draft, prev, next);
    assert.equal(rebased.speed, 1.1);
    assert.equal(rebased.voice, 'bf_emma');
    assert.deepEqual(rebased.lexicons, ['a', 'b']);
  });

  it('detects voice/speed changes and non-default pacing cleanly', () => {
    assert.equal(hasVoiceOrSpeedChanged(makeConfig(), makeConfig()), false);
    assert.equal(hasVoiceOrSpeedChanged(makeConfig(), makeConfig({ speed: 1.1 })), true);
    assert.equal(hasVoiceOrSpeedChanged(makeConfig(), makeConfig({ voice: 'bf_emma' })), true);

    assert.equal(hasNonDefaultPacing(makeConfig(), SAMPLE_VOICES), false);
    assert.equal(hasNonDefaultPacing(makeConfig({ speed: 1.05 }), SAMPLE_VOICES), true);
    assert.equal(hasNonDefaultPacing(makeConfig({ lexicons: ['fantasy'] }), SAMPLE_VOICES), true);
    assert.equal(hasNonDefaultPacing(makeConfig({ lang: 'a' }), SAMPLE_VOICES), true);
    assert.equal(
      hasNonDefaultPacing(makeConfig({ pauses: { ...DEFAULT_PAUSES, heading: 1.5 } }), SAMPLE_VOICES),
      true
    );
    assert.equal(formatSpeedLabel(1), '1.0×');
    assert.equal(formatSpeedLabel(1.05), '1.05×');
  });
});

describe('groupVoicesByAccent & filterLinkCandidates', () => {
  it('groups voices by accent and retains unknown current voice', () => {
    const groups = groupVoicesByAccent(SAMPLE_VOICES, 'custom_v', 'b');
    assert.equal(groups.length, 2);
    assert.equal(groups[0].label, 'British');
    assert.equal(groups[0].voices[0].id, 'custom_v');
    assert.equal(groups[1].label, 'American');
    assert.equal(groups[1].voices.length, 2);
  });

  it('filters link candidates accurately in both add-audio and add-epub modes', () => {
    const books: BookSummary[] = [
      makeDetail({ slug: 'cur', title: 'Current EPUB' }).summary,
      makeDetail({ slug: 'ext-audio', title: 'Dune Audio', author: 'Frank Herbert', origin: 'external', has_epub: false, audio_source: 'imported' }).summary,
      makeDetail({ slug: 'managed-audio', title: 'Managed Audio', origin: 'managed', has_epub: false, audio_source: 'imported' }).summary,
      makeDetail({ slug: 'unmatched-epub', title: 'Dune', author: 'Frank Herbert', origin: 'managed', has_epub: true, audio_source: 'tts' }).summary,
      makeDetail({ slug: 'paired-epub', title: 'Already Paired', has_epub: true, audio_source: 'imported' }).summary,
    ];

    const audioCands = filterLinkCandidates(books, 'cur', 'add-audio', 'dune');
    assert.deepEqual(audioCands.map((b) => b.slug), ['ext-audio']);

    const epubCands = filterLinkCandidates(books, 'ext-audio', 'add-epub', 'dune');
    assert.deepEqual(epubCands.map((b) => b.slug), ['unmatched-epub']);
  });
});

describe('summarizeBookAudioRow & summarizeStudioRow', () => {
  it('summarizes every book kind with active voice name when TTS', () => {
    assert.equal(
      summarizeBookAudioRow(makeDetail({ rendered_chapters: 0 }), SAMPLE_VOICES),
      'No audio yet · Lewis'
    );
    assert.equal(
      summarizeBookAudioRow(
        makeDetail({ rendered_chapters: 0, voice: '' }, { voice: '' }),
        SAMPLE_VOICES
      ),
      'No audio yet'
    );
    assert.equal(
      summarizeBookAudioRow(
        makeDetail({ rendered_chapters: 2 }, {}, { chapters: makeChapters(4, 2) }),
        SAMPLE_VOICES
      ),
      '2 of 4 chapters · Lewis'
    );
    assert.equal(
      summarizeBookAudioRow(
        makeDetail({ rendered_chapters: 4 }, {}, { chapters: makeChapters(4, 4) }),
        SAMPLE_VOICES
      ),
      'All 4 chapters · Lewis'
    );
    assert.equal(
      summarizeBookAudioRow(
        makeDetail({ rendered_chapters: 1 }, {}, { chapters: makeChapters(1, 1) }),
        SAMPLE_VOICES
      ),
      '1 chapter · Lewis'
    );
    assert.equal(
      summarizeBookAudioRow(
        makeDetail({ has_epub: true, epub_extracted: false, audio_source: 'tts' }),
        SAMPLE_VOICES
      ),
      'No audio yet · Lewis'
    );
    assert.equal(
      summarizeBookAudioRow(
        makeDetail({ has_epub: false, audio_source: 'imported' }),
        SAMPLE_VOICES
      ),
      'Audiobook only'
    );
    assert.equal(
      summarizeBookAudioRow(
        makeDetail({ has_epub: true, audio_source: 'imported', has_alignment: true }),
        SAMPLE_VOICES
      ),
      'Paired · Synced'
    );
    assert.equal(
      summarizeBookAudioRow(
        makeDetail({ has_epub: true, audio_source: 'imported', has_alignment: false }),
        SAMPLE_VOICES
      ),
      'Paired · Not synced yet'
    );
  });

  it('summarizes Narration studio row including scan unknown counts', () => {
    assert.equal(
      summarizeStudioRow(makeDetail({ has_epub: true, epub_extracted: false })),
      'Pronunciation, dictionary and script'
    );
    assert.equal(
      summarizeStudioRow(makeDetail({ has_scan: true, scan_unknowns: 1 })),
      'Pronunciation and script · 1 unknown word'
    );
    assert.equal(
      summarizeStudioRow(makeDetail({ has_scan: true, scan_unknowns: 14 })),
      'Pronunciation and script · 14 unknown words'
    );
    assert.equal(
      summarizeStudioRow(makeDetail({ has_scan: false, scan_unknowns: 0 })),
      'Pronunciation, dictionary and script'
    );
  });
});

describe('formatGenerateMissingLabel, isFirstTimeNarrationSetup & shouldCollapseAudioChapters', () => {
  it('formats voice-aware generate labels for full and partial renders', () => {
    assert.equal(formatGenerateMissingLabel(24, 'Lewis', false), 'Generate 24 chapters with Lewis');
    assert.equal(formatGenerateMissingLabel(1, 'Emma', false), 'Generate 1 chapter with Emma');
    assert.equal(
      formatGenerateMissingLabel(3, 'Lewis', true),
      'Generate 3 remaining chapters with Lewis'
    );
    assert.equal(formatGenerateMissingLabel(1, '', true), 'Generate 1 remaining chapter');
    assert.equal(formatGenerateMissingLabel(12, '', false), 'Generate audio for 12 chapters');
    assert.equal(formatGenerateMissingLabel(0, 'Lewis', false, true), 'Generate with Lewis');
    assert.equal(formatGenerateMissingLabel(0, '', false, true), 'Generate audio');
  });

  it('identifies first-time narration setup for both extracted and unextracted unrendered TTS without an active job', () => {
    const unrendered = computeManageAudioState(makeDetail({ rendered_chapters: 0 }));
    const unextracted = computeManageAudioState(
      makeDetail({ origin: 'external', has_epub: true, epub_extracted: false, rendered_chapters: 0 }, {}, { chapters: [] })
    );
    const partial = computeManageAudioState(
      makeDetail({ rendered_chapters: 1 }, {}, { chapters: makeChapters(4, 1) })
    );
    const imported = computeManageAudioState(
      makeDetail({ audio_source: 'imported', has_epub: true })
    );
    const runningJob: JobRow = {
      id: 'j1',
      kind: 'render',
      book_slug: 'test-book',
      status: 'running',
      progress: 0.2,
      message: 'Rendering',
      created_at: '2026-01-01T00:00:00Z',
    };

    assert.equal(isFirstTimeNarrationSetup(unrendered, null), true);
    assert.equal(isFirstTimeNarrationSetup(unextracted, null), true);
    assert.equal(isFirstTimeNarrationSetup(unrendered, runningJob), false);
    assert.equal(isFirstTimeNarrationSetup(partial, null), false);
    assert.equal(isFirstTimeNarrationSetup(imported, null), false);
  });

  it('collapses uniform lists >=7 chapters and >40 chapter lists while keeping partial/warning lists open', () => {
    // Small uniform lists stay open
    assert.equal(shouldCollapseAudioChapters(makeChapters(6, 0), false, true), false);
    assert.equal(shouldCollapseAudioChapters(makeChapters(6, 6), false, true), false);
    // Uniform lists of >=7 chapters collapse
    assert.equal(shouldCollapseAudioChapters(makeChapters(7, 0), false, true), true);
    assert.equal(shouldCollapseAudioChapters(makeChapters(24, 24), false, true), true);
    // Partial renders (mixed states) stay expanded up to 40 chapters
    assert.equal(shouldCollapseAudioChapters(makeChapters(12, 5), false, true), false);
    // Paired books with a low-match sync warning stay expanded so warnings are visible
    const pairedWithWarning = makeChapters(10, 10, 96);
    pairedWithWarning[3] = { ...pairedWithWarning[3], match_pct: 62 };
    assert.equal(shouldCollapseAudioChapters(pairedWithWarning, true, true), false);
    // Uniform paired books collapse
    assert.equal(shouldCollapseAudioChapters(makeChapters(10, 10, 96), true, true), true);
    // Very long books (>40 chapters) always collapse even if partial
    assert.equal(shouldCollapseAudioChapters(makeChapters(45, 10), false, true), true);
    // Empty lists do not collapse
    assert.equal(shouldCollapseAudioChapters([], false, true), false);
  });
});
