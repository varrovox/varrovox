import test from 'node:test';
import assert from 'node:assert/strict';

import {
  UNCATEGORIZED_GENRE,
  bookMatchesGenre,
  computeAvailableGenres,
  countUncategorizedGenreBooks,
  formatGenres,
  parseGenres,
  resolveGenreDisplayName,
  toggleGenreInString,
} from '../src/lib/genre.ts';

test('parseGenres splits multi-genre strings, cleans BISAC/MARC paths, and drops placeholders', () => {
  assert.deepEqual(parseGenres(''), []);
  assert.deepEqual(parseGenres('#genre'), []);
  assert.deepEqual(parseGenres('Audiobook'), []);
  assert.deepEqual(parseGenres('Audiobook, General, #genre, Books, Unknown'), []);
  assert.deepEqual(parseGenres('Science Fiction'), ['Science Fiction']);
  assert.deepEqual(parseGenres('Science Fiction, Space Opera, Military Sci-Fi'), [
    'Science Fiction',
    'Space Opera',
    'Military Sci-Fi',
  ]);
  assert.deepEqual(parseGenres('Fantasy; Epic Fantasy; fantasy'), ['Fantasy', 'Epic Fantasy']);
  assert.deepEqual(parseGenres('BUS050000 BUSINESS & ECONOMICS / Personal Finance / General'), [
    'Personal Finance',
  ]);
  assert.deepEqual(parseGenres('FIC028000 FICTION / SCIENCE FICTION / GENERAL'), [
    'Science Fiction',
  ]);
  assert.deepEqual(parseGenres('FIC000000 FICTION / General'), ['Fiction']);
  assert.deepEqual(parseGenres('Adultery -- Fiction'), ['Fiction']);
  assert.deepEqual(parseGenres('Historical fiction -- England'), ['Historical fiction']);
  assert.deepEqual(parseGenres('Sci-Fi/Fantasy'), ['Sci-Fi/Fantasy']);
  assert.deepEqual(parseGenres('YA, Fantasy'), ['YA', 'Fantasy']);
  assert.deepEqual(parseGenres('2020-2025'), []);
  assert.deepEqual(parseGenres('FIC028000'), []);
  assert.equal(formatGenres(['  Fantasy , Space Opera ', 'fantasy', '#genre', 'Sci-Fi']), 'Fantasy, Space Opera, Sci-Fi');
});

test('computeAvailableGenres unifies casing, ranks by frequency, and counts uncategorized books', () => {
  const books = [
    { genre: 'sci-fi, Space Opera' },
    { genre: 'Sci-Fi, Fantasy' },
    { genre: 'Sci-Fi' },
    { genre: 'Fantasy' },
    { genre: 'Audiobook' },
    { genre: '#genre' },
    { genre: '' },
    { genre: 'BUS050000 BUSINESS & ECONOMICS / Personal Finance / General' },
  ];

  const available = computeAvailableGenres(books);
  assert.deepEqual(available, [
    { name: 'Sci-Fi', key: 'sci-fi', count: 3 },
    { name: 'Fantasy', key: 'fantasy', count: 2 },
    { name: 'Personal Finance', key: 'personal finance', count: 1 },
    { name: 'Space Opera', key: 'space opera', count: 1 },
  ]);
  assert.equal(countUncategorizedGenreBooks(books), 3);

  assert.equal(resolveGenreDisplayName('sci-fi', available), 'Sci-Fi');
  assert.equal(resolveGenreDisplayName(UNCATEGORIZED_GENRE, available), 'No genre');
  assert.equal(resolveGenreDisplayName('History', available), 'History');
});

test('bookMatchesGenre and toggleGenreInString handle multi-genre and uncategorized sentinel', () => {
  assert.equal(bookMatchesGenre('Science Fiction, Space Opera', 'space opera'), true);
  assert.equal(bookMatchesGenre('Science Fiction, Space Opera', 'Fantasy'), false);
  assert.equal(bookMatchesGenre('Audiobook', UNCATEGORIZED_GENRE), true);
  assert.equal(bookMatchesGenre('#genre', UNCATEGORIZED_GENRE), true);
  assert.equal(bookMatchesGenre('History', UNCATEGORIZED_GENRE), false);

  assert.equal(toggleGenreInString('', 'Fantasy'), 'Fantasy');
  assert.equal(toggleGenreInString('Fantasy', 'Sci-Fi'), 'Fantasy, Sci-Fi');
  assert.equal(toggleGenreInString('Fantasy, Sci-Fi', 'fantasy'), 'Sci-Fi');
  assert.equal(toggleGenreInString('Fantasy', 'Fantasy'), '');
});
