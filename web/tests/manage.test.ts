import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import type { BookConfig, BookDetail, JobRow, MetadataCandidate } from '../src/lib/api';
import {
  buildApplyMetadataPayload,
  buildBookSettingsPatch,
  buildMatchReviewRows,
  computeManageFilesState,
  defaultMatchFieldChecks,
  draftFromBookConfig,
  findActivePackageJobs,
  formatCandidateMeta,
  formatCandidateSeries,
  isBookSettingsDirty,
  parseSeriesIndexDraft,
  parseYearDraft,
  rebaseBookDetailsDraft,
  sameList,
  validateBookDetailsDraft,
} from '../src/lib/manage.ts';

function makeConfig(overrides: Partial<BookConfig> = {}): BookConfig {
  return {
    title: 'Unsouled',
    subtitle: 'Cradle Book 1',
    author: 'Will Wight',
    series: 'Cradle',
    series_index: 1,
    narrator: 'Travis Baldree',
    audio_source: 'tts',
    year: 2016,
    genre: 'Fantasy',
    language: 'en',
    isbn: '9781959001003',
    identifiers: [],
    description: 'Sacred artists follow a thousand Paths to power.',
    cover: 'cover.jpg',
    voice: 'bm_lewis',
    lang: 'b',
    speed: 1.0,
    lexicons: ['fantasy'],
    tags: ['fiction', 'family'],
    pauses: {
      heading: 0.8,
      subheading: 0.6,
      paragraph: 0.4,
      section: 1.0,
      chapter_start: 0.5,
      chapter_end: 1.2,
    },
    chapters: [{ title: 'Chapter 1', file: '01.md' }],
    ...overrides,
  };
}

function makeDetail(
  summaryOverrides: Partial<BookDetail['summary']> = {},
  configOverrides: Partial<BookConfig> = {},
  detailOverrides: Partial<BookDetail> = {}
): BookDetail {
  const config = makeConfig(configOverrides);
  return {
    summary: {
      slug: 'unsouled',
      title: config.title,
      subtitle: config.subtitle,
      author: config.author,
      series: config.series,
      series_index: config.series_index,
      narrator: config.narrator,
      audio_source: config.audio_source,
      origin: 'managed',
      year: config.year,
      genre: config.genre,
      isbn: config.isbn,
      voice: config.voice,
      lang: config.lang,
      speed: config.speed,
      cover_path: 'cover.jpg',
      has_epub: true,
      epub_extracted: true,
      has_external_audio: false,
      is_legacy: false,
      has_scan: true,
      has_alignment: true,
      has_m4b: false,
      has_readaloud: false,
      chapter_count: 10,
      rendered_chapters: 10,
      total_duration_ms: 3600000,
      scan_unknowns: 0,
      tags: [...config.tags],
      added_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-02T00:00:00Z',
      ...summaryOverrides,
    },
    config,
    chapters: Array.from({ length: 10 }, (_, i) => ({
      index: i + 1,
      title: `Chapter ${i + 1}`,
      file: `${String(i + 1).padStart(2, '0')}.md`,
      stem: `${String(i + 1).padStart(2, '0')}`,
      enabled: true,
      rendered: true,
      duration_ms: 360000,
      segments: 20,
    })),
    all_scripts: [],
    ...detailOverrides,
  };
}

describe('draftFromBookConfig & buildBookSettingsPatch', () => {
  it('shows empty strings for zero year and zero book number', () => {
    const cfg = makeConfig({ year: 0, series: '', series_index: 0 });
    const draft = draftFromBookConfig(cfg);
    assert.equal(draft.year, '');
    assert.equal(draft.series_index, '');
  });

  it('returns {} when unchanged', () => {
    const saved = makeConfig();
    const draft = draftFromBookConfig(saved);
    assert.deepEqual(buildBookSettingsPatch(saved, draft), {});
    assert.equal(isBookSettingsDirty(saved, draft), false);
  });

  it('returns {} for whitespace-only differences', () => {
    const saved = makeConfig();
    const draft = {
      ...draftFromBookConfig(saved),
      title: '  Unsouled  ',
      author: ' Will Wight ',
      narrator: ' Travis Baldree ',
      series: ' Cradle ',
      series_index: ' 1 ',
      year: ' 2016 ',
      genre: ' Fantasy ',
      isbn: ' 9781959001003 ',
      tags: ['FAMILY', '  fiction  '],
    };
    assert.deepEqual(buildBookSettingsPatch(saved, draft), {});
    assert.equal(isBookSettingsDirty(saved, draft), false);
  });

  it('emits a single key when one field changes', () => {
    const saved = makeConfig();
    const draft = { ...draftFromBookConfig(saved), title: '  Unsouled (Special)  ' };
    assert.deepEqual(buildBookSettingsPatch(saved, draft), { title: 'Unsouled (Special)' });
    assert.equal(isBookSettingsDirty(saved, draft), true);
  });

  it('treats an emptied title as unchanged', () => {
    const saved = makeConfig();
    const draft = { ...draftFromBookConfig(saved), title: '   ' };
    assert.deepEqual(buildBookSettingsPatch(saved, draft), {});
    assert.equal(isBookSettingsDirty(saved, draft), false);
  });

  it('emits series_index only when only the book number changes', () => {
    const saved = makeConfig({ series: 'Cradle', series_index: 1 });
    const draft = { ...draftFromBookConfig(saved), series_index: '2.5' };
    assert.deepEqual(buildBookSettingsPatch(saved, draft), { series_index: 2.5 });
  });

  it('emits series, series_index 0, and clear_series true when removing the series', () => {
    const saved = makeConfig({ series: 'Cradle', series_index: 3 });
    const draft = { ...draftFromBookConfig(saved), series: '', series_index: '3' };
    assert.deepEqual(buildBookSettingsPatch(saved, draft), {
      series: '',
      series_index: 0,
      clear_series: true,
    });
  });

  it('forces book number to zero when no series is set', () => {
    const saved = makeConfig({ series: '', series_index: 0 });
    const draft = { ...draftFromBookConfig(saved), series_index: '4' };
    assert.deepEqual(buildBookSettingsPatch(saved, draft), {});
  });

  it('a year or book number that is not plain digits is left out of the patch', () => {
    const saved = makeConfig({ year: 2016, series: 'Cradle', series_index: 2 });
    const d1 = { ...draftFromBookConfig(saved), year: '2021.6', series_index: '-3' };
    assert.deepEqual(buildBookSettingsPatch(saved, d1), {});

    const d2 = { ...draftFromBookConfig(saved), year: '2021', series_index: '3' };
    assert.deepEqual(buildBookSettingsPatch(saved, d2), { year: 2021, series_index: 3 });
  });

  it('compares shelves with sameList semantics and never emits narration keys', () => {
    const saved = makeConfig({ tags: ['family', 'fiction'] });
    assert.equal(sameList(['fiction', 'family'], ['family', 'fiction']), true);
    assert.equal(sameList(['fiction'], ['family', 'fiction']), false);

    const sameDraft = { ...draftFromBookConfig(saved), tags: ['fiction', 'family'] };
    assert.deepEqual(buildBookSettingsPatch(saved, sameDraft), {});

    const changedDraft = {
      ...draftFromBookConfig(saved),
      author: 'Will Wight Jr.',
      tags: ['kids', 'family', 'fiction'],
    };
    const patch = buildBookSettingsPatch(saved, changedDraft);
    assert.deepEqual(patch, {
      author: 'Will Wight Jr.',
      tags: ['kids', 'family', 'fiction'],
    });
    for (const forbidden of ['voice', 'lang', 'speed', 'lexicons', 'pauses', 'chapters']) {
      assert.equal(forbidden in patch, false);
    }
  });
});

describe('numbers typed into Year and Book number', () => {
  it('reads digits strictly and refuses the rest', () => {
    assert.equal(parseYearDraft(''), 0);
    assert.equal(parseYearDraft(' 2016 '), 2016);
    for (const junk of ['20x1', 'abc', '-3', '1e3', '0x7E1', '20160', '2016.5']) {
      assert.equal(parseYearDraft(junk), null, junk);
    }
    assert.equal(parseSeriesIndexDraft(''), 0);
    assert.equal(parseSeriesIndexDraft('2'), 2);
    assert.equal(parseSeriesIndexDraft('2.5'), 2.5);
    assert.equal(parseSeriesIndexDraft('2,5'), 2.5);
    assert.equal(parseSeriesIndexDraft('2.'), 2);
    for (const junk of ['abc', '-1', '1e3', '1.555', '.5']) {
      assert.equal(parseSeriesIndexDraft(junk), null, junk);
    }
  });

  it('never turns an unreadable number into a saved zero', () => {
    const saved = makeConfig();
    const draft = { ...draftFromBookConfig(saved), year: '2016x', series_index: 'abc' };
    assert.deepEqual(buildBookSettingsPatch(saved, draft), {});
    assert.deepEqual(Object.keys(validateBookDetailsDraft(draft)).sort(), ['series_index', 'year']);
  });

  it('does not flag an odd saved number the user has not touched, and keeps other fields saveable', () => {
    const saved = makeConfig({ year: 12345 });
    const draft = { ...draftFromBookConfig(saved), genre: 'Epic Fantasy' };
    assert.deepEqual(validateBookDetailsDraft(draft, saved), {});
    assert.deepEqual(buildBookSettingsPatch(saved, draft), { genre: 'Epic Fantasy' });
    assert.deepEqual(Object.keys(validateBookDetailsDraft({ ...draft, year: '123456' }, saved)), ['year']);
  });

  it('text that cannot be saved still counts as unsaved, so Discard stays', () => {
    const saved = makeConfig();
    const draft = { ...draftFromBookConfig(saved), year: '20165' };
    assert.deepEqual(buildBookSettingsPatch(saved, draft), {});
    assert.equal(isBookSettingsDirty(saved, draft), true);
  });

  it('does not flag a book number while there is no series', () => {
    const saved = makeConfig({ series: '', series_index: 0 });
    const draft = { ...draftFromBookConfig(saved), series_index: 'abc' };
    assert.deepEqual(validateBookDetailsDraft(draft), {});
  });

  it('a saved book number with more decimals than the field shows is not an edit', () => {
    const saved = makeConfig({ series_index: 1.555 });
    const draft = draftFromBookConfig(saved);
    assert.equal(draft.series_index, '1.55');
    assert.deepEqual(buildBookSettingsPatch(saved, draft), {});
  });
});

describe('rebaseBookDetailsDraft', () => {
  it('untouched fields follow the server, touched fields keep what was typed', () => {
    const prev = makeConfig({ narrator: '', year: 0, genre: '', tags: ['kids'] });
    const next = makeConfig({ narrator: 'Travis Baldree', year: 2016, genre: 'Fantasy', tags: ['kids', 'family'] });
    const draft = { ...draftFromBookConfig(prev), title: 'Unsouled, edited' };
    const rebased = rebaseBookDetailsDraft(draft, prev, next);
    assert.equal(rebased.title, 'Unsouled, edited');
    assert.equal(rebased.narrator, 'Travis Baldree');
    assert.equal(rebased.year, '2016');
    assert.deepEqual(rebased.tags, ['kids', 'family']);
    // The save that follows sends the edit and nothing the server changed meanwhile.
    assert.deepEqual(buildBookSettingsPatch(next, rebased), { title: 'Unsouled, edited' });
  });

  it('an untouched draft becomes the new saved state', () => {
    const prev = makeConfig();
    const next = makeConfig({ author: 'W. Wight', series_index: 2 });
    const rebased = rebaseBookDetailsDraft(draftFromBookConfig(prev), prev, next);
    assert.deepEqual(rebased, draftFromBookConfig(next));
    assert.equal(isBookSettingsDirty(next, rebased), false);
  });

  it('keeps a space typed at the end of a word while the saved value has not moved', () => {
    const prev = makeConfig({ author: 'Sanderson' });
    const draft = { ...draftFromBookConfig(prev), author: 'Sanderson ' };
    assert.equal(rebaseBookDetailsDraft(draft, prev, prev).author, 'Sanderson ');
    const next = makeConfig({ author: 'Brandon Sanderson' });
    assert.equal(rebaseBookDetailsDraft(draft, prev, next).author, 'Brandon Sanderson');
  });

  it('a field edited on both sides keeps the typed value', () => {
    const prev = makeConfig({ genre: 'Fantasy', tags: [] });
    const next = makeConfig({ genre: 'Epic Fantasy', tags: ['family'] });
    const draft = { ...draftFromBookConfig(prev), genre: 'Progression Fantasy', tags: ['kids'] };
    const rebased = rebaseBookDetailsDraft(draft, prev, next);
    assert.equal(rebased.genre, 'Progression Fantasy');
    assert.deepEqual(rebased.tags, ['kids']);
  });
});

describe('computeManageFilesState', () => {
  it('handles unrendered managed EPUB with visible disabled reasons', () => {
    const detail = makeDetail(
      { has_alignment: false, rendered_chapters: 0 },
      {},
      { readaloud_path: '', m4b_path: '' }
    );
    const files = computeManageFilesState(detail, {
      export_readaloud_enabled: true,
      export_m4b_enabled: true,
    });
    assert.equal(files.readaloud.visible, true);
    assert.equal(files.readaloud.canBuild, false);
    assert.equal(files.readaloud.buildLabel, 'Build');
    assert.equal(files.readaloud.disabledReason, 'Generate or sync audio first');
    assert.equal(files.readaloud.canSendToFolder, false);

    assert.equal(files.m4b.visible, true);
    assert.equal(files.m4b.canBuild, false);
    assert.equal(files.m4b.buildLabel, 'Build');
    assert.equal(files.m4b.disabledReason, 'Generate audio for every chapter first');
    assert.equal(files.m4b.stateText, 'For Audiobookshelf, Plex and Apple Books');
    assert.equal(files.original.visible, true);
  });

  it('handles published and stale M4B states', () => {
    const pub = makeDetail(
      {},
      {},
      {
        readaloud_path: 'book.epub',
        m4b_path: 'book.m4b',
        published_m4b: true,
        published_m4b_path: '/audiobooks/Will Wight/Unsouled.m4b',
      }
    );
    const pubFiles = computeManageFilesState(pub, {
      export_readaloud_enabled: true,
      export_m4b_enabled: false,
    });
    assert.equal(pubFiles.readaloud.buildLabel, 'Rebuild');
    assert.equal(pubFiles.readaloud.canSendToFolder, true);
    assert.equal(pubFiles.m4b.buildLabel, 'Rebuild');
    assert.equal(pubFiles.m4b.stateText, 'Published to /audiobooks/Will Wight/Unsouled.m4b');
    assert.equal(pubFiles.m4b.canSendToFolder, false);

    const stale = makeDetail(
      {},
      {},
      {
        m4b_path: 'book.m4b',
        published_m4b: true,
        published_m4b_stale: true,
      }
    );
    const staleFiles = computeManageFilesState(stale, null);
    assert.equal(staleFiles.m4b.isOutOfDate, true);
    assert.equal(staleFiles.m4b.buildLabel, 'Republish');
    assert.equal(
      staleFiles.m4b.stateText,
      'Out of date. Audio or details changed since it was published.'
    );
    assert.deepEqual(staleFiles.m4b.buildOpts, { m4b: true, readaloud: false, publish: true });
  });

  it('hides M4B build for external paired audio and hides EPUB rows for audio-only books', () => {
    const extPaired = makeDetail(
      { origin: 'external', has_external_audio: true, audio_source: 'imported' },
      { audio_source: 'imported' },
      { external_audio_tracks: 1 }
    );
    const extFiles = computeManageFilesState(extPaired, null);
    assert.equal(extFiles.m4b.visible, false);
    assert.equal(extFiles.readaloud.visible, true);
    assert.equal(extFiles.original.visible, true);

    const audioOnly = makeDetail(
      { origin: 'managed', has_epub: false, audio_source: 'imported', rendered_chapters: 3 },
      { audio_source: 'imported' }
    );
    const aoFiles = computeManageFilesState(audioOnly, null);
    assert.equal(aoFiles.readaloud.visible, false);
    assert.equal(aoFiles.original.visible, false);
    assert.equal(aoFiles.m4b.visible, true);
    assert.equal(aoFiles.m4b.canBuild, true);
  });
});

describe('findActivePackageJobs', () => {
  it('maps running/queued package jobs for this slug to their target rows', () => {
    const jobs: JobRow[] = [
      {
        id: 'j1',
        book_slug: 'unsouled',
        kind: 'package',
        status: 'running',
        params_json: JSON.stringify({ m4b: false, readaloud: true }),
        progress_pct: 42,
        progress_msg: 'Packing EPUB…',
        result_json: '',
        error: '',
        created_at: '',
        started_at: '',
        finished_at: '',
      },
      {
        id: 'j2',
        book_slug: 'unsouled',
        kind: 'package',
        status: 'queued',
        params_json: JSON.stringify({ m4b: true, readaloud: false, publish: true }),
        progress_pct: 0,
        progress_msg: '',
        result_json: '',
        error: '',
        created_at: '',
        started_at: '',
        finished_at: '',
      },
      {
        id: 'j3',
        book_slug: 'other',
        kind: 'package',
        status: 'running',
        params_json: JSON.stringify({ m4b: true, readaloud: true }),
        progress_pct: 90,
        progress_msg: '',
        result_json: '',
        error: '',
        created_at: '',
        started_at: '',
        finished_at: '',
      },
    ];
    const found = findActivePackageJobs(jobs, 'unsouled');
    assert.equal(found.readaloud?.id, 'j1');
    assert.equal(found.m4b?.id, 'j2');
  });
});

describe('MatchMetadata helpers', () => {
  const cand: MetadataCandidate = {
    id: 'aud-1',
    source: 'audible',
    source_label: 'Audible',
    title: 'Unsouled',
    author: 'Will Wight',
    narrator: 'Travis Baldree',
    series: 'Cradle',
    series_index: 1,
    year: 2016,
    genre: 'Progression Fantasy',
    isbn: '9781959001003',
    asin: 'B07T123456',
    description: 'Full synopsis here.',
    cover_url: 'https://example.test/cover.jpg',
    author_was_narrator: true,
  };

  it('formats candidate meta and series in plain sentence form', () => {
    assert.equal(
      formatCandidateMeta(cand),
      'Audible · Will Wight · narrated by Travis Baldree · 2016'
    );
    assert.equal(formatCandidateSeries(cand), 'Cradle, book 1');
    assert.equal(formatCandidateSeries({ series: 'Cradle', series_index: 0 }), 'Cradle');
  });

  it('defaults missing fields and author/narrator swap fixes like legacy', () => {
    const detail = makeDetail(
      { cover_path: '', audio_source: 'imported' },
      {
        author: 'Travis Baldree',
        narrator: '',
        series: '',
        series_index: 0,
        year: 0,
        genre: 'Fantasy',
        isbn: '',
        description: '',
        audio_source: 'imported',
      }
    );
    const missing = defaultMatchFieldChecks(detail, cand, true);
    assert.deepEqual(missing, {
      cover: true,
      title: false,
      author: true,
      narrator: true,
      series: true,
      year: true,
      genre: false,
      isbn: true,
      description: true,
    });

    const payload = buildApplyMetadataPayload(cand, missing);
    assert.equal(payload.title, undefined);
    assert.equal(payload.genre, undefined);
    assert.equal(payload.author, 'Will Wight');
    assert.equal(payload.narrator, 'Travis Baldree');
    assert.equal(payload.series, 'Cradle');
    assert.equal(payload.series_index, 1);
    assert.equal(payload.asin, 'B07T123456');

    const rows = buildMatchReviewRows(detail, cand);
    const authorRow = rows.find((r) => r.key === 'author');
    assert.equal(authorRow?.hint, 'Will Wight\nNow: Travis Baldree');
    const yearRow = rows.find((r) => r.key === 'year');
    assert.equal(yearRow?.hint, '2016');

    // Placeholder genres ("Audiobook", "#genre") count as missing so Match Metadata pre-checks Genre
    const junkGenreDetail = makeDetail(
      { audio_source: 'imported' },
      { genre: 'Audiobook', audio_source: 'imported' }
    );
    assert.equal(defaultMatchFieldChecks(junkGenreDetail, cand, true).genre, true);
  });

  it('rebasing live server-side shelf tag changes preserves unsaved Details edits', () => {
    const before = makeConfig({ title: 'Original Title', tags: ['fiction'] });
    const draft = draftFromBookConfig(before);
    draft.title = 'Edited Title';
    // Live ShelfPicker updates config.tags on server without touching draft.tags
    const after = makeConfig({ title: 'Original Title', tags: ['fiction', 'family'] });
    const rebased = rebaseBookDetailsDraft(draft, before, after);
    assert.equal(rebased.title, 'Edited Title');
    assert.deepEqual(rebased.tags, ['fiction', 'family']);
    assert.equal(isBookSettingsDirty(after, rebased), true);
    assert.deepEqual(buildBookSettingsPatch(after, rebased), { title: 'Edited Title' });
  });
});
