import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import type {
  ChapterScriptView,
  JobRow,
  LexiconDoc,
  ProposalRow,
  ScanReport,
  ScriptSentence,
} from '../src/lib/api.ts';
import {
  buildAppliesToOptions,
  buildChapterScopeOptions,
  buildLexiconEntryFromDraft,
  buildSayOverrideFromDraft,
  collectProposalScriptChapters,
  computeStudioTabCounts,
  countScriptStates,
  countUnknownByFreq,
  countUrlUnknowns,
  defaultChapterScope,
  defaultSymbolsSubTab,
  defaultUnknownFreqMode,
  describeStudioRegenPrompt,
  detectBackmatterChapters,
  draftFromLexiconEntry,
  emptyPendingRegen,
  extractSentenceWords,
  filterHeteronyms,
  filterLexiconEntries,
  filterNumericItems,
  filterRefsOrSymbols,
  filterScriptSentences,
  filterUnknownWords,
  findActiveStudioJob,
  hasScanReport,
  formatBulkProposalResult,
  formatLexiconReplacement,
  formatOccurrencesCount,
  isBackmatterChapter,
  isUrlToken,
  lookupProposalSentenceText,
  recordLexiconChangeForRegen,
  recordScriptChangeForRegen,
  removeLexiconEntryFromDoc,
  scopeScanReport,
  sliceStudioWindow,
  stripContextEllipses,
  summarizeProposal,
  upsertLexiconEntry,
  validatePronunciationFixDraft,
} from '../src/lib/studio.ts';

const SAMPLE_SCAN: ScanReport = {
  exists: true,
  unknown: [
    {
      word: 'Lindon',
      count: 735,
      phonemes: ["l'ɪndən"],
      occurrences: [{ chapter_file: '01-ch1.md', sentence_id: 'p001-s0001', context: '…And Lindon knew…' }],
    },
    {
      word: 'https://example.com/very/long/url',
      count: 1,
      phonemes: [],
      occurrences: [{ chapter_file: '01-ch1.md', sentence_id: 'p001-s0002', context: 'Visit https://example.com/very/long/url.' }],
    },
    {
      word: 'www.varrovox.com',
      count: 2,
      phonemes: [],
      occurrences: [{ chapter_file: '01-ch1.md', sentence_id: 'p001-s0003', context: 'See www.varrovox.com.' }],
    },
  ],
  heteronyms: [
    {
      word: 'read',
      variants: [
        {
          phonemes: 'ɹiːd',
          count: 4,
          occurrences: [{ chapter_file: '01-ch1.md', sentence_id: 'p001-s0004', context: 'I will read it.' }],
        },
        {
          phonemes: 'ɹɛd',
          count: 2,
          occurrences: [{ chapter_file: '02-ch2.md', sentence_id: 'p002-s0001', context: 'He had read it yesterday.' }],
        },
      ],
    },
  ],
  numeric: [
    {
      word: 'IBM',
      count: 12,
      phonemes: 'aɪbiːɛm',
      occurrences: [{ chapter_file: '01-ch1.md', sentence_id: 'p001-s0005', context: 'Working at IBM.' }],
    },
  ],
  refs: [
    { chapter_file: '01-ch1.md', sentence_id: 'p001-s0006', match: 'Figure 1', context: 'As shown in Figure 1.' },
  ],
  symbols: [
    { chapter_file: '01-ch1.md', sentence_id: 'p001-s0007', match: '§', context: 'Under § 4 of the charter.' },
  ],
};

describe('studio scan filters, counts, and windows', () => {
  it('filters unknown words by query and hideUrls toggle', () => {
    assert.equal(isUrlToken('https://example.com'), true);
    assert.equal(isUrlToken('www.test.org'), true);
    assert.equal(isUrlToken('Lindon'), false);
    assert.equal(countUrlUnknowns(SAMPLE_SCAN), 2);
    assert.equal(filterUnknownWords(SAMPLE_SCAN, '', false).length, 3);
    assert.equal(filterUnknownWords(SAMPLE_SCAN, '', true).length, 1);
    assert.equal(filterUnknownWords(SAMPLE_SCAN, 'ɪndən', false)[0].word, 'Lindon');
    assert.equal(stripContextEllipses('…And Lindon knew…'), 'And Lindon knew');
    assert.equal(formatOccurrencesCount(1), '1 time');
    assert.equal(formatOccurrencesCount(735), '735 times');
  });

  it('filters heteronyms, numeric items, and refs/symbols', () => {
    assert.equal(filterHeteronyms(SAMPLE_SCAN, 'yesterday').length, 1);
    assert.equal(filterHeteronyms(SAMPLE_SCAN, 'ɹiːd').length, 1);
    assert.equal(filterHeteronyms(SAMPLE_SCAN, 'nomatch').length, 0);

    assert.equal(filterNumericItems(SAMPLE_SCAN, 'ibm').length, 1);
    assert.equal(filterNumericItems(SAMPLE_SCAN, 'aɪbiː').length, 1);

    assert.equal(defaultSymbolsSubTab(SAMPLE_SCAN), 'refs');
    assert.equal(defaultSymbolsSubTab({ exists: true, refs: [], symbols: SAMPLE_SCAN.symbols }), 'symbols');
    assert.equal(filterRefsOrSymbols(SAMPLE_SCAN, 'refs', 'figure')[0].match, 'Figure 1');
    assert.equal(filterRefsOrSymbols(SAMPLE_SCAN, 'symbols', '§')[0].match, '§');
  });

  it('filters script sentences by state mode and search query', () => {
    const sentences: ScriptSentence[] = [
      { seg_id: 'p001-s0001', kind: 'sentence', source_text: 'Original one.', script_text: 'Original one.', modified: false, skipped: false },
      { seg_id: 'p001-s0002', kind: 'sentence', source_text: 'Original two.', script_text: 'Edited two.', modified: true, skipped: false },
      { seg_id: 'p001-s0003', kind: 'caption', source_text: 'Figure caption.', script_text: '', modified: true, skipped: true },
    ];
    assert.deepEqual(countScriptStates(sentences), { all: 3, edited: 1, skipped: 1 });
    assert.equal(filterScriptSentences(sentences, 'all', '').length, 3);
    assert.deepEqual(
      filterScriptSentences(sentences, 'edited', '').map((s) => s.seg_id),
      ['p001-s0002']
    );
    assert.deepEqual(
      filterScriptSentences(sentences, 'skipped', '').map((s) => s.seg_id),
      ['p001-s0003']
    );
    assert.deepEqual(
      filterScriptSentences(sentences, 'all', 'p001-s0002').map((s) => s.seg_id),
      ['p001-s0002']
    );
  });

  it('slices 40-row windows and computes tab counts', () => {
    const many = Array.from({ length: 185 }, (_, i) => i);
    const collapsed = sliceStudioWindow(many, false);
    assert.equal(collapsed.visible.length, 40);
    assert.equal(collapsed.hasMore, true);
    assert.equal(collapsed.total, 185);

    const expanded = sliceStudioWindow(many, true);
    assert.equal(expanded.visible.length, 185);
    assert.equal(expanded.hasMore, false);

    const proposals: ProposalRow[] = [
      { id: '1', book_slug: 'b', kind: 'lexicon', target: 'Lindon', payload_json: '{}', rationale: '', status: 'pending', created_at: '' },
      { id: '2', book_slug: 'b', kind: 'sentence_skip', target: 'p1', payload_json: '{}', rationale: '', status: 'accepted', created_at: '' },
    ];
    const lex: LexiconDoc = { name: 'book', lang: 'b', entries: [{ word: 'Lindon', respell: 'LIN-dun' }] };
    assert.deepEqual(computeStudioTabCounts(SAMPLE_SCAN, proposals, lex), {
      unknown: 3,
      heteronyms: 1,
      numeric: 1,
      symbols: 2,
      pendingProposals: 1,
      fixes: 1,
    });
  });
});

describe('lexicon draft validation, upsert, remove, and applies-to options', () => {
  it('builds Applies to options with book first and shared dictionaries after', () => {
    const opts = buildAppliesToOptions([
      { name: 'golf', lang: 'b', entry_count: 14 },
      { name: 'fantasy', lang: 'b', entry_count: 8 },
    ]);
    assert.deepEqual(opts, [
      { value: 'book', label: 'This book only' },
      { value: 'golf', label: 'Every book using “golf”' },
      { value: 'fantasy', label: 'Every book using “fantasy”' },
    ]);
  });

  it('validates drafts and builds SayOverride cleanly', () => {
    const empty = draftFromLexiconEntry(undefined, '', '', 'b');
    assert.equal(validatePronunciationFixDraft(empty).ok, false);

    const wordOnly = draftFromLexiconEntry(undefined, 'Nicklaus', 'Jack Nicklaus.', 'b');
    assert.equal(validatePronunciationFixDraft(wordOnly).ok, false);
    assert.equal(buildSayOverrideFromDraft(wordOnly, 'b'), undefined);

    const valid = { ...wordOnly, respell: 'NICK-lus', ipa: 'ˈnɪkləs', caseSensitive: true };
    assert.equal(validatePronunciationFixDraft(valid).ok, true);
    assert.deepEqual(buildSayOverrideFromDraft(valid, 'a'), {
      word: 'Nicklaus',
      ipa: { a: 'ˈnɪkləs' },
      respell: 'NICK-lus',
      case: true,
    });
  });

  it('upserts while preserving other dialects and note, and removes back to identical doc', () => {
    const initial: LexiconDoc = {
      name: 'book',
      lang: 'b',
      entries: [
        {
          word: 'Nicklaus',
          ipa: { a: 'ˈnɪkləs', b: 'ˈnɪkləs' },
          respell: 'NICK-lus',
          note: 'Golfer',
        },
      ],
    };

    // Update British IPA only -> preserves American IPA and note
    const draft = draftFromLexiconEntry(initial.entries[0], 'Nicklaus', '', 'b');
    draft.ipa = 'ˈnɪkləs2';
    const updated = buildLexiconEntryFromDraft(draft, 'b', initial.entries[0]);
    assert.deepEqual(updated.ipa, { a: 'ˈnɪkləs', b: 'ˈnɪkləs2' });
    assert.equal(updated.note, 'Golfer');

    // Add a new word then remove it -> returns exact initial entries
    const addDraft = {
      target: 'book',
      word: 'Madra',
      respell: 'MAH-druh',
      say: '',
      ipa: '',
      ph: '',
      example: 'It is madra.',
      caseSensitive: false,
    };
    const { doc: afterAdd } = upsertLexiconEntry(initial, addDraft, 'b');
    assert.equal(afterAdd.entries.length, 2);
    assert.equal(filterLexiconEntries(afterAdd, 'mah-druh').length, 1);

    const afterRemove = removeLexiconEntryFromDoc(afterAdd, 'Madra');
    assert.deepEqual(afterRemove, initial);
    assert.equal(formatLexiconReplacement(addDraft, 'b').text, 'Sounds like MAH-druh');
  });
});

describe('renaming a fix onto another fix', () => {
  it('replaces the other entry instead of leaving two for one word', () => {
    const doc: LexiconDoc = {
      name: 'book',
      lang: 'b',
      entries: [
        { word: 'Lindon', respell: 'LIN-dun' },
        { word: 'Yerin', respell: 'YEH-rin' },
      ],
    };
    const draft = draftFromLexiconEntry(doc.entries[0], 'Lindon', '', 'b');
    draft.word = 'Yerin';
    const { doc: next } = upsertLexiconEntry(doc, draft, 'b', 'Lindon');
    assert.deepEqual(next.entries.map((e) => e.word), ['Yerin']);
    assert.equal(next.entries[0].respell, 'LIN-dun');
  });
});

describe('proposal summaries and active studio jobs', () => {
  it('summarizes lexicon, sentence_edit, and sentence_skip proposals safely', () => {
    const lexProp: ProposalRow = {
      id: 'p1',
      book_slug: 'b',
      kind: 'lexicon',
      target: 'Lindon',
      payload_json: JSON.stringify({
        word: 'Lindon',
        respell: 'LIN-dun',
        ipa: { b: 'ˈlɪndən' },
        example: 'Lindon bowed.',
      }),
      rationale: 'Proper noun',
      status: 'pending',
      created_at: '',
    };
    const s1 = summarizeProposal(lexProp);
    assert.equal(s1.kindLabel, 'Pronunciation');
    assert.equal(s1.canListen, true);
    assert.equal(s1.listenText, 'Lindon bowed.');
    assert.equal(s1.listenOverride?.respell, 'LIN-dun');
    assert.equal(s1.phonemes, 'b: /ˈlɪndən/');

    const editProp: ProposalRow = {
      id: 'p2',
      book_slug: 'b',
      kind: 'sentence_edit',
      target: 'p001-s0004',
      payload_json: JSON.stringify({
        chapter_file: '01-ch1.md',
        old_text: 'He read the scroll.',
        new_text: 'He [read](/ɹɛd/) the scroll.',
      }),
      rationale: 'Past tense',
      status: 'pending',
      created_at: '',
    };
    const s2 = summarizeProposal(editProp);
    assert.equal(s2.kindLabel, 'Sentence edit');
    assert.equal(s2.canListen, true);
    assert.equal(s2.beforeText, 'He read the scroll.');
    assert.equal(s2.afterText, 'He [read](/ɹɛd/) the scroll.');

    const skipProp: ProposalRow = {
      id: 'p3',
      book_slug: 'b',
      kind: 'sentence_skip',
      target: 'p001-s0009',
      payload_json: JSON.stringify({ chapter_file: '01-ch1.md', source_text: 'See Figure 2.' }),
      rationale: 'Visual reference',
      status: 'rejected',
      created_at: '',
    };
    const s3 = summarizeProposal(skipProp);
    assert.equal(s3.kindLabel, 'Skip sentence');
    assert.equal(s3.statusLabel, 'Rejected');
    assert.equal(s3.canListen, false);
    assert.equal(s3.afterText, 'Skipped in narration');

    assert.equal(formatBulkProposalResult('accept', 4, 0), 'Accepted 4 suggestions.');
    assert.equal(formatBulkProposalResult('reject', 3, 1), 'Rejected 3 suggestions; 1 failed.');
  });

  it('finds active scan and prep_ai jobs for the current book only', () => {
    const jobs: JobRow[] = [
      { id: '1', book_slug: 'other', kind: 'scan', status: 'running', progress_pct: 50, error: '', created_at: '', updated_at: '' },
      { id: '2', book_slug: 'demo', kind: 'prep_ai', status: 'queued', progress_pct: 0, error: '', created_at: '', updated_at: '' },
    ];
    assert.equal(findActiveStudioJob(jobs, 'demo', 'scan'), null);
    assert.equal(findActiveStudioJob(jobs, 'demo', 'prep_ai')?.id, '2');
  });
});

describe('hasScanReport', () => {
  it('treats a report without an exists flag as scanned', () => {
    // The scan endpoint returns the stored report as-is; only a missing
    // report carries `exists: false`.
    assert.equal(hasScanReport({ unknown: [] } as unknown as ScanReport), true);
    assert.equal(hasScanReport({ exists: true } as ScanReport), true);
  });

  it('treats a missing report as not scanned', () => {
    assert.equal(hasScanReport({ exists: false } as ScanReport), false);
    assert.equal(hasScanReport(null), false);
  });
});

describe('extractSentenceWords', () => {
  it('extracts distinct 2+ letter words including Unicode, apostrophes, hyphens, and strips links/asterisks', () => {
    const words = extractSentenceWords(
      '*Chloé* and [Renée](/ɹəneɪ/) saw a well-known golfer’s putt, putting golf—a game of 42!'
    );
    assert.deepEqual(words, [
      'Chloé',
      'and',
      'Renée',
      'saw',
      'well-known',
      'golfer’s',
      'putt',
      'putting',
      'golf',
      'game',
      'of',
    ]);
  });

  it('deduplicates case-insensitively and returns empty array when no usable words exist', () => {
    assert.deepEqual(extractSentenceWords('Golf, golf, GOLF!'), ['Golf']);
    assert.deepEqual(extractSentenceWords('123 — 456 ... * a I !'), []);
  });
});

describe('proposal Before sentence lookup from chapter scripts', () => {
  it('collects unique chapter files only from sentence_edit and sentence_skip proposals', () => {
    const rows: ProposalRow[] = [
      { id: '1', book_slug: 'b', kind: 'lexicon', target: 'Lindon', payload_json: '{"word":"Lindon"}', rationale: '', status: 'pending', created_at: '' },
      { id: '2', book_slug: 'b', kind: 'sentence_edit', target: 'p001-s0001', payload_json: '{"chapter_file":"01-ch1.md","sentence_id":"p001-s0001","new_text":"Hi"}', rationale: '', status: 'pending', created_at: '' },
      { id: '3', book_slug: 'b', kind: 'sentence_skip', target: 'p001-s0002', payload_json: '{"chapter_file":"01-ch1.md","sentence_id":"p001-s0002"}', rationale: '', status: 'pending', created_at: '' },
      { id: '4', book_slug: 'b', kind: 'sentence_skip', target: 'p002-s0001', payload_json: '{"chapter_file":"02-ch2.md","sentence_id":"p002-s0001"}', rationale: '', status: 'pending', created_at: '' },
    ];
    assert.deepEqual(collectProposalScriptChapters(rows), ['01-ch1.md', '02-ch2.md']);
  });

  it('fills beforeText for server sentence_edit and sentence_skip payloads and returns empty on missing or failed script', () => {
    const script: ChapterScriptView = {
      chapter_file: '01-ch1.md',
      raw: '',
      sentences: [
        { seg_id: 'p001-s0001', source_text: 'Original one.', script_text: 'Current spoken one.', modified: true, skipped: false },
        { seg_id: 'p001-s0002', source_text: 'Caption text.', script_text: '', modified: true, skipped: true },
      ],
    };
    const editProp: ProposalRow = {
      id: 'e1',
      book_slug: 'b',
      kind: 'sentence_edit',
      target: 'p001-s0001',
      payload_json: JSON.stringify({ chapter_file: '01-ch1.md', sentence_id: 'p001-s0001', new_text: 'Revised one.' }),
      rationale: 'Clearer phrasing',
      status: 'pending',
      created_at: '',
    };
    const skipProp: ProposalRow = {
      id: 's1',
      book_slug: 'b',
      kind: 'sentence_skip',
      target: 'p001-s0002',
      payload_json: JSON.stringify({ chapter_file: '01-ch1.md', sentence_id: 'p001-s0002' }),
      rationale: 'Visual caption',
      status: 'pending',
      created_at: '',
    };
    const missingProp: ProposalRow = {
      id: 'm1',
      book_slug: 'b',
      kind: 'sentence_skip',
      target: 'p999-s0001',
      payload_json: JSON.stringify({ chapter_file: '01-ch1.md', sentence_id: 'p999-s0001' }),
      rationale: '',
      status: 'pending',
      created_at: '',
    };

    const byChapter = { '01-ch1.md': script, '02-failed.md': null };
    assert.equal(summarizeProposal(editProp, byChapter).beforeText, 'Current spoken one.');
    assert.equal(summarizeProposal(skipProp, byChapter).beforeText, 'Caption text.');
    assert.equal(summarizeProposal(missingProp, byChapter).beforeText, '');
    assert.equal(lookupProposalSentenceText('02-failed.md', 'p001-s0001', byChapter), '');
    assert.equal(summarizeProposal(editProp).beforeText, '');
    // Once accepted, the script holds the new wording: it is no longer the "before".
    const accepted: ProposalRow = { ...editProp, status: 'accepted' };
    assert.equal(summarizeProposal(accepted, byChapter).beforeText, '');
    assert.deepEqual(collectProposalScriptChapters([accepted]), []);
    assert.deepEqual(collectProposalScriptChapters([accepted, skipProp]), ['01-ch1.md']);
    // A rejected edit and a resolved skip left the sentence as it was, so it still shows.
    const rejected: ProposalRow = { ...editProp, status: 'rejected' };
    assert.equal(summarizeProposal(rejected, byChapter).beforeText, 'Current spoken one.');
    assert.equal(summarizeProposal({ ...skipProp, status: 'accepted' }, byChapter).beforeText, 'Caption text.');
    assert.deepEqual(collectProposalScriptChapters([rejected]), ['01-ch1.md']);
    assert.equal(summarizeProposal(editProp, byChapter).canListenBefore, false);
    assert.equal(summarizeProposal(skipProp, byChapter).canListenBefore, false);
    const lexProp: ProposalRow = {
      id: 'l1',
      book_slug: 'b',
      kind: 'lexicon',
      target: 'Croesus',
      payload_json: JSON.stringify({ word: 'Croesus', respell: 'KREE-sus', example: 'Croesus ruled Lydia.' }),
      rationale: 'Wikipedia pronunciation',
      status: 'pending',
      created_at: '',
    };
    const lexSummary = summarizeProposal(lexProp);
    assert.equal(lexSummary.canListen, true);
    assert.equal(lexSummary.canListenBefore, true);
  });
});

describe('studio chapter scoping and frequency triage', () => {
  const CHAPTERS = [
    { file: '01-title.md', title: 'Title Page' },
    { file: '02-intro.md', title: 'Introduction' },
    { file: '03-trans.md', title: 'Translator’s Note' },
    { file: '04-bib.md', title: 'Select Bibliography' },
    { file: '05-book1.md', title: 'Book One' },
    { file: '06-notes.md', title: 'Explanatory Notes' },
    { file: '07-notes2.md', title: 'Books Five and Six' },
    { file: '08-textual.md', title: 'Textual Notes' },
    { file: '09-star.md', title: '* For enareis and other' },
  ];

  it('detects front/back matter chapters while keeping narrative chapters', () => {
    assert.equal(isBackmatterChapter('Select Bibliography'), true);
    assert.equal(isBackmatterChapter('Explanatory Notes'), true);
    assert.equal(isBackmatterChapter('Introduction'), false);
    assert.equal(isBackmatterChapter('Translator’s Note'), false);

    const bm = detectBackmatterChapters(CHAPTERS);
    assert.equal(bm.has('01-title.md'), true);
    assert.equal(bm.has('04-bib.md'), true);
    assert.equal(bm.has('06-notes.md'), true);
    assert.equal(bm.has('07-notes2.md'), true);
    assert.equal(bm.has('08-textual.md'), true);
    assert.equal(bm.has('09-star.md'), true);
    assert.equal(bm.has('02-intro.md'), false);
    assert.equal(bm.has('03-trans.md'), false);
    assert.equal(bm.has('05-book1.md'), false);

    assert.equal(defaultChapterScope(CHAPTERS), 'main');
    assert.equal(defaultChapterScope([{ file: '01.md', title: 'Chapter 1' }]), 'all');

    const opts = buildChapterScopeOptions(CHAPTERS);
    assert.equal(opts[0].value, 'main');
    assert.equal(opts[0].label, 'Main chapters (3 of 9)');
    assert.equal(opts[1].value, 'all');
  });

  it('scopes scan report to main chapters or a single chapter and recomputes counts', () => {
    const scan: ScanReport = {
      exists: true,
      unknown: [
        {
          word: 'Lloyd',
          count: 94,
          phonemes: ['lˈYd'],
          occurrences: [{ chapter_file: '04-bib.md', sentence_id: 'p4-s1', text: 'Lloyd', phonemes: 'lˈYd', context: 'Lloyd vol. iv' }],
        },
        {
          word: 'Artemisium',
          count: 3,
          phonemes: ['ˌɑːtɪmˈɪsiəm'],
          occurrences: [
            { chapter_file: '05-book1.md', sentence_id: 'p5-s1', text: 'Artemisium', phonemes: 'ˌɑːtɪmˈɪsiəm', context: 'Near Artemisium.' },
            { chapter_file: '05-book1.md', sentence_id: 'p5-s2', text: 'Artemisium', phonemes: 'ˌɑːtɪmˈɪsiəm', context: 'At Artemisium.' },
            { chapter_file: '06-notes.md', sentence_id: 'p6-s1', text: 'Artemisium', phonemes: 'ˌɑːtɪmˈɪsiəm', context: 'See Artemisium.' },
          ],
        },
      ],
      refs: [
        { chapter_file: '04-bib.md', sentence_id: 'p4-s1', match: '(1)', context: 'bib ref' },
        { chapter_file: '05-book1.md', sentence_id: 'p5-s3', match: 'Map 1', context: 'See Map 1' },
      ],
      symbols: [
        { chapter_file: '06-notes.md', sentence_id: 'p6-s2', match: '/', context: 'iii/3' },
      ],
    };

    const mainScoped = scopeScanReport(scan, CHAPTERS, 'main')!;
    assert.equal(mainScoped.unknown?.length, 1);
    assert.equal(mainScoped.unknown?.[0].word, 'Artemisium');
    assert.equal(mainScoped.unknown?.[0].count, 2);
    assert.equal(mainScoped.refs?.length, 1);
    assert.equal(mainScoped.symbols?.length, 0);

    const singleScoped = scopeScanReport(scan, CHAPTERS, '04-bib.md')!;
    assert.equal(singleScoped.unknown?.length, 1);
    assert.equal(singleScoped.unknown?.[0].word, 'Lloyd');
  });

  it('defaults large unknown lists to frequent words and filters by frequency mode', () => {
    const bigList = [
      ...Array.from({ length: 15 }, (_, i) => ({ word: `Freq${i}`, count: 8, phonemes: [], occurrences: [] })),
      ...Array.from({ length: 20 }, (_, i) => ({ word: `Rep${i}`, count: 2, phonemes: [], occurrences: [] })),
      ...Array.from({ length: 50 }, (_, i) => ({ word: `Once${i}`, count: 1, phonemes: [], occurrences: [] })),
    ];
    assert.deepEqual(countUnknownByFreq(bigList), { all: 85, repeated: 35, frequent: 15 });
    assert.equal(defaultUnknownFreqMode(bigList), '5+');
    assert.equal(defaultUnknownFreqMode(bigList.slice(0, 30)), 'all');

    const scan: ScanReport = { exists: true, unknown: bigList };
    assert.equal(filterUnknownWords(scan, '', false, '5+').length, 15);
    assert.equal(filterUnknownWords(scan, '', false, '2+').length, 35);
    assert.equal(filterUnknownWords(scan, '', false, 'all').length, 85);
  });
});

describe('studio post-fix regeneration tracking and prompts', () => {
  const chapters = [
    { file: '01-ch1.md', index: 1, rendered: true },
    { file: '02-ch2.md', index: 2, rendered: false },
    { file: '03-ch3.md', index: 3, rendered: true },
  ];

  it('records only rendered chapters for script edits, deduplicated and sorted', () => {
    let pending = emptyPendingRegen();
    pending = recordScriptChangeForRegen(pending, '02-ch2.md', chapters);
    assert.deepEqual(pending.chapterIndices, []);

    pending = recordScriptChangeForRegen(pending, '03-ch3.md', chapters);
    pending = recordScriptChangeForRegen(pending, '01-ch1.md', chapters);
    pending = recordScriptChangeForRegen(pending, '03-ch3.md', chapters);
    assert.deepEqual(pending.chapterIndices, [1, 3]);
    assert.equal(pending.bookWide, false);
  });

  it('tracks book-wide lexicon changes only when audio is already rendered', () => {
    const untouched = recordLexiconChangeForRegen(emptyPendingRegen(), 0);
    assert.equal(untouched.bookWide, false);

    const dirty = recordLexiconChangeForRegen(emptyPendingRegen(), 2);
    assert.equal(dirty.bookWide, true);
  });

  it('describes surgical chapter, book-wide, and unrendered-ready prompts honestly', () => {
    // Imported books never offer TTS regeneration
    assert.equal(
      describeStudioRegenPrompt(
        { chapterIndices: [1], bookWide: true },
        {
          isImported: true,
          renderedChapters: 2,
          totalChapters: 3,
          canGenerate: false,
          hasAnyFixSavedInSession: true,
        }
      ),
      null
    );

    // Single rendered chapter edited in Script
    assert.deepEqual(
      describeStudioRegenPrompt(
        { chapterIndices: [3], bookWide: false },
        {
          isImported: false,
          renderedChapters: 2,
          totalChapters: 3,
          canGenerate: true,
          hasAnyFixSavedInSession: true,
        }
      ),
      {
        mode: 'chapters',
        message: 'Existing audio uses the previous script for chapter 3.',
        primaryLabel: 'Regenerate chapter 3',
        chapterIndices: [3],
      }
    );

    // Multiple rendered chapters edited in Script
    assert.deepEqual(
      describeStudioRegenPrompt(
        { chapterIndices: [1, 3], bookWide: false },
        {
          isImported: false,
          renderedChapters: 2,
          totalChapters: 3,
          canGenerate: true,
          hasAnyFixSavedInSession: true,
        }
      ),
      {
        mode: 'chapters',
        message: 'Existing audio uses the previous script for 2 chapters.',
        primaryLabel: 'Regenerate 2 chapters',
        chapterIndices: [1, 3],
      }
    );

    // Book-wide lexicon change takes precedence over chapter-only notice and matches full-book count
    assert.deepEqual(
      describeStudioRegenPrompt(
        { chapterIndices: [1], bookWide: true },
        {
          isImported: false,
          renderedChapters: 10,
          totalChapters: 24,
          canGenerate: true,
          hasAnyFixSavedInSession: true,
        }
      ),
      {
        mode: 'book-wide',
        message: 'Existing audio keeps the previous pronunciation until you regenerate.',
        regenerateAllLabel: 'Regenerate all 24 chapters',
      }
    );

    // Unrendered book after saving fixes in Studio offers direct generation
    assert.deepEqual(
      describeStudioRegenPrompt(emptyPendingRegen(), {
        isImported: false,
        renderedChapters: 0,
        totalChapters: 24,
        canGenerate: true,
        hasAnyFixSavedInSession: true,
        voiceName: 'Lewis',
      }),
      {
        mode: 'unrendered-ready',
        message: 'Ready to generate audio with Lewis?',
        primaryLabel: 'Generate 24 chapters',
      }
    );

    // Unrendered book before any fix in session stays quiet
    assert.equal(
      describeStudioRegenPrompt(emptyPendingRegen(), {
        isImported: false,
        renderedChapters: 0,
        totalChapters: 24,
        canGenerate: true,
        hasAnyFixSavedInSession: false,
        voiceName: 'Lewis',
      }),
      null
    );
  });
});
