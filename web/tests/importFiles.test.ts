import assert from 'node:assert/strict';
import test from 'node:test';

import {
  ACCEPTED_EBOOK_EXTENSIONS,
  ACCEPTED_IMPORT_EXTENSIONS,
  classifyUploadFiles,
  formatImportNotice,
  isSupportedEbookFilename,
  stripEbookExt,
} from '../src/lib/importFormats.ts';

test('ebook filename helpers accept all reflowable ebooks, prose docs, and PDFs', () => {
  for (const name of [
    'Book.epub',
    'Kindle.azw3',
    'OldKindle.MOBI',
    'Format.kf8',
    'Novel.fb2',
    'Draft.docx',
    'Essay.md',
    'Notes.markdown',
    'Story.txt',
    'Article.html',
    'Page.htm',
    'Memo.rtf',
    'Brief.PDF',
  ]) {
    assert.equal(isSupportedEbookFilename(name), true, `expected ${name} supported`);
    assert.ok(stripEbookExt(name).length > 0 && !stripEbookExt(name).includes('.'));
  }

  for (const bad of ['comic.cbz', 'manga.cbr', 'archive.zip', 'malware.exe', 'audio.m4b']) {
    assert.equal(isSupportedEbookFilename(bad), false, `expected ${bad} not an ebook`);
  }

  const importSet = new Set(ACCEPTED_IMPORT_EXTENSIONS.split(','));
  for (const ext of ACCEPTED_EBOOK_EXTENSIONS.split(',')) {
    assert.equal(isSupportedEbookFilename(`Sample${ext}`), true, `accept list ext ${ext} must be accepted`);
    assert.equal(importSet.has(ext), true, `accept list ext ${ext} must be in ACCEPTED_IMPORT_EXTENSIONS`);
  }
});

test('formatImportNotice tailors messages for EPUB, convertible ebooks, and PDFs', () => {
  assert.equal(formatImportNotice('Dune.epub'), 'Adding Dune…');
  assert.equal(formatImportNotice('Dune.azw3'), 'Converting and adding Dune…');
  assert.match(formatImportNotice('Brief.pdf'), /Converting PDF.*review chapters before rendering/i);
});

test('classifyUploadFiles protects audiobook drops from companion PDFs/TXT clutter', () => {
  // 1. Audiobook folder drop with companion PDF and tracklist TXT -> stays audio-only
  const folderDrop = classifyUploadFiles([
    { name: '01.mp3', webkitRelativePath: 'MyAudio/01.mp3' },
    { name: 'Supplemental Material.pdf', webkitRelativePath: 'MyAudio/Supplemental Material.pdf' },
    { name: '00 - Tracklist.txt', webkitRelativePath: 'MyAudio/00 - Tracklist.txt' },
  ]);
  assert.equal(folderDrop.audios.length, 1);
  assert.equal(folderDrop.ebooks.length, 0);

  // 2. Audiobook folder drop containing a strict ebook (.azw3) + audio -> pairs the ebook
  const pairedFolder = classifyUploadFiles([
    { name: '01.mp3', webkitRelativePath: 'Paired/01.mp3' },
    { name: 'Novel.azw3', webkitRelativePath: 'Paired/Novel.azw3' },
    { name: 'Supplemental Material.pdf', webkitRelativePath: 'Paired/Supplemental Material.pdf' },
  ]);
  assert.equal(pairedFolder.audios.length, 1);
  assert.equal(pairedFolder.ebooks.length, 1);
  assert.equal(pairedFolder.ebooks[0].name, 'Novel.azw3');

  // 3. Flat selection with explicit non-clutter PDF + M4B -> allowed to pair
  const explicitPair = classifyUploadFiles([
    { name: 'Report.pdf' },
    { name: 'Report.m4b' },
  ]);
  assert.equal(explicitPair.ebooks.length, 1);
  assert.equal(explicitPair.audios.length, 1);

  // 4. Flat selection with Supplemental Material.pdf + M4B -> clutter dropped
  const flatClutter = classifyUploadFiles([
    { name: 'Supplemental Material.pdf' },
    { name: '00 - Tracklist.txt' },
    { name: 'Book.m4b' },
  ]);
  assert.equal(flatClutter.ebooks.length, 0);
  assert.equal(flatClutter.audios.length, 1);
});
