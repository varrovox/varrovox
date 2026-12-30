import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { SlugRenames } from '../src/lib/slugRenames.ts';
import { NavMemory } from '../src/lib/navMemory.ts';

describe('SlugRenames', () => {
  it('sends old detail and manage addresses to the renamed slug and leaves others alone', () => {
    const r = new SlugRenames();
    r.record('series', 'old-name', 'new-name');
    assert.equal(r.resolve('/series/old-name'), '/series/new-name');
    assert.equal(r.resolve('/series/old-name?q=1'), '/series/new-name?q=1');
    assert.equal(r.resolve('/series/old-name/manage'), '/series/new-name/manage');
    assert.equal(r.resolve('/series/new-name'), null);
    assert.equal(r.resolve('/authors/old-name'), null);
    assert.equal(r.resolve('/series'), null);
    assert.equal(r.resolve('/books/old-name'), null);
  });

  it('follows a chain of renames and forgets a rename that was undone', () => {
    const r = new SlugRenames();
    r.record('authors', 'a', 'b');
    r.record('authors', 'b', 'c');
    assert.equal(r.resolve('/authors/a'), '/authors/c');
    r.record('authors', 'c', 'a');
    assert.equal(r.resolve('/authors/a'), null);
    assert.equal(r.resolve('/authors/b'), '/authors/a');
  });

  it('does not redirect once something else uses the old slug', () => {
    const r = new SlugRenames();
    r.record('collections', 'old', 'new');
    assert.equal(r.resolve('/collections/old', (_k, s) => s === 'old'), null);
    assert.equal(r.resolve('/collections/old', () => false), '/collections/new');
  });

  it('rewrites the paths the nav mirror recorded so Back still matches its target', () => {
    const r = new SlugRenames();
    const nav = new NavMemory('/series');
    nav.recordPush('/series/old-name');
    nav.recordPush('/series/old-name/manage');
    r.record('series', 'old-name', 'new-name');
    nav.rewritePaths((p) => r.resolve(p));
    assert.equal(nav.currentPath(), '/series/new-name/manage');
    assert.equal(nav.canGoBackTo('/series/new-name'), true);
  });
});
