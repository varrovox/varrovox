import test from 'node:test';
import assert from 'node:assert/strict';

import {
  _resetBackStackForTests,
  initBackStack,
  isCurrentBackLayerOrphaned,
  pushBackLayer,
} from '../src/lib/backStack.ts';

interface HistoryEntry {
  state: any;
  url: string;
}

function installFakeWindow(initialUrl = 'http://localhost/#/books/galaxy-in-flames', asyncBack = false) {
  const entries: HistoryEntry[] = [{ state: null, url: initialUrl }];
  let index = 0;
  let backCalls = 0;
  const listeners = new Map<string, Set<() => void>>();

  const emitPopState = () => {
    for (const fn of [...(listeners.get('popstate') || [])]) {
      fn();
    }
  };

  const stepBack = () => {
    backCalls++;
    if (index <= 0) return;
    index--;
    fakeWindow.location.href = entries[index].url;
    if (asyncBack) {
      queueMicrotask(emitPopState);
    } else {
      emitPopState();
    }
  };

  const fakeWindow: any = {
    location: { href: initialUrl },
    history: {
      get state() {
        return entries[index]?.state ?? null;
      },
      get length() {
        return entries.length;
      },
      pushState(state: any, _title: string, url?: string) {
        entries.splice(index + 1);
        const nextUrl = url ?? fakeWindow.location.href;
        entries.push({ state: state === undefined ? null : structuredClone(state), url: nextUrl });
        index = entries.length - 1;
        fakeWindow.location.href = nextUrl;
      },
      back() {
        stepBack();
      },
    },
    addEventListener(type: string, fn: () => void) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type)!.add(fn);
    },
    removeEventListener(type: string, fn: () => void) {
      listeners.get(type)?.delete(fn);
    },
  };

  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = fakeWindow;
  _resetBackStackForTests();

  return {
    get index() {
      return index;
    },
    get state() {
      return fakeWindow.history.state;
    },
    get url() {
      return fakeWindow.location.href;
    },
    get backCalls() {
      return backCalls;
    },
    navigateRoute(url: string) {
      fakeWindow.history.pushState(null, '', url);
    },
    pressBack() {
      stepBack();
    },
    async flush() {
      for (let i = 0; i < 6; i++) {
        await Promise.resolve();
      }
    },
    restore() {
      _resetBackStackForTests();
      if (prevWindow === undefined) delete (globalThis as any).window;
      else (globalThis as any).window = prevWindow;
    },
  };
}

test('backStack handles plain push and pop cleanly', () => {
  const env = installFakeWindow();
  try {
    let popped = 0;
    pushBackLayer(() => popped++);
    assert.equal(env.index, 1);
    assert.equal(env.state?.__vvBackLayer, 1);

    env.pressBack();
    assert.equal(popped, 1);
    assert.equal(env.index, 0);
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('backStack release of the top layer steps back to base without invoking onPop', () => {
  const env = installFakeWindow();
  try {
    let popped = 0;
    const release = pushBackLayer(() => popped++);
    assert.equal(env.index, 1);

    release();
    release(); // idempotent
    assert.equal(popped, 0);
    assert.equal(env.index, 0);
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('backStack skips orphaned layer entries after sheet-to-drawer or sheet-to-confirm handoff', async () => {
  for (const asyncBack of [false, true]) {
    const env = installFakeWindow('http://localhost/#/', asyncBack);
    try {
      let poppedA = 0;
      let poppedB = 0;
      const releaseA = pushBackLayer(() => poppedA++);
      pushBackLayer(() => poppedB++);

      // Sheet A hands off to drawer/confirm B: B is on top when A releases.
      releaseA();
      assert.equal(env.index, 2);
      assert.equal(env.state?.__vvBackLayer, 2);

      // One Back closes B and skips the orphaned entry for A to land on base.
      env.pressBack();
      await env.flush();
      assert.equal(poppedB, 1);
      assert.equal(poppedA, 0);
      assert.equal(env.index, 0);
      assert.equal(env.state, null);
    } finally {
      env.restore();
    }
  }
});

test('backStack preserves stacked active layers when both remain open', () => {
  const env = installFakeWindow();
  try {
    let poppedA = 0;
    let poppedB = 0;
    pushBackLayer(() => poppedA++);
    pushBackLayer(() => poppedB++);

    env.pressBack();
    assert.equal(poppedB, 1);
    assert.equal(poppedA, 0);
    assert.equal(env.index, 1);
    assert.equal(env.state?.__vvBackLayer, 1);

    env.pressBack();
    assert.equal(poppedA, 1);
    assert.equal(env.index, 0);
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('backStack skips orphaned layer when returning from a route pushed above it', async () => {
  for (const asyncBack of [false, true]) {
    const env = installFakeWindow('http://localhost/#/books/galaxy-in-flames', asyncBack);
    try {
      let poppedSheet = 0;
      const releaseSheet = pushBackLayer(() => poppedSheet++);

      // Sheet closes and navigates to classic manage route.
      env.navigateRoute('http://localhost/#/books/galaxy-in-flames/manage');
      releaseSheet();
      assert.equal(env.index, 2);
      assert.equal(env.state, null);
      assert.equal(env.url, 'http://localhost/#/books/galaxy-in-flames/manage');

      // One Back returns to the book page with history.state === null (no dead entry left).
      env.pressBack();
      await env.flush();
      assert.equal(poppedSheet, 0);
      assert.equal(env.index, 0);
      assert.equal(env.state, null);
      assert.equal(env.url, 'http://localhost/#/books/galaxy-in-flames');
    } finally {
      env.restore();
    }
  }
});

test('backStack does not double-back when B.onPop synchronously releases A', async () => {
  const env = installFakeWindow('http://localhost/#/', true);
  try {
    let releaseA: () => void = () => {};
    releaseA = pushBackLayer(() => {});
    pushBackLayer(() => {
      releaseA();
    });

    env.pressBack();
    await env.flush();
    assert.equal(env.index, 0);
    assert.equal(env.state, null);
    // 1 user back + 1 skip past orphaned A = 2 total (never 3).
    assert.equal(env.backCalls, 2);
  } finally {
    env.restore();
  }
});

test('backStack seeds ids above any existing history.state layer id after reload', async () => {
  const env = installFakeWindow('http://localhost/#/books/galaxy-in-flames', true);
  try {
    // Simulate a page reload while a previous session left { __vvBackLayer: 3 } on top of base.
    (globalThis as any).window.history.pushState({ __vvBackLayer: 3 }, '', 'http://localhost/#/books/galaxy-in-flames');
    _resetBackStackForTests();

    let popped = 0;
    pushBackLayer(() => popped++);
    assert.equal(env.state?.__vvBackLayer, 4);

    // One Back closes the new sheet AND skips the orphaned reload entry (id 3) to land on null.
    env.pressBack();
    await env.flush();
    assert.equal(popped, 1);
    assert.equal(env.index, 0);
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('initBackStack skips an orphaned layer entry left below before a reload without any pushBackLayer (0.7)', async () => {
  const env = installFakeWindow('http://localhost/#/', true);
  try {
    // Previous page load pushed a search layer on '/' then navigated to '/books/a', then reloaded on '/books/a'.
    (globalThis as any).window.history.pushState({ __vvNav: 1, __vvBackLayer: 1 }, '', 'http://localhost/#/');
    env.navigateRoute('http://localhost/#/books/a');
    _resetBackStackForTests();

    // New page load calls initBackStack() at startup (no pushBackLayer yet).
    initBackStack();

    // One Back from '/books/a' lands on the orphaned layer entry and immediately skips it to base (index 0).
    env.pressBack();
    await env.flush();
    assert.equal(env.index, 0);
    assert.equal(env.url, 'http://localhost/#/');
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('initBackStack seeds nextId above dead pre-reload layer ids so multi-step jump closes live layer and skips dead entry', async () => {
  const env = installFakeWindow('http://localhost/#/', true);
  try {
    // Earlier page load left a dead layer (id 1) below '/books/a'.
    (globalThis as any).window.history.pushState({ __vvNav: 1, __vvBackLayer: 1 }, '', 'http://localhost/#/');
    env.navigateRoute('http://localhost/#/books/a');
    _resetBackStackForTests();

    // New page load initializes backStack and opens a live sheet on '/books/a'.
    initBackStack();
    let popped = 0;
    pushBackLayer(() => popped++);
    const liveId = env.state?.__vvBackLayer as number;
    assert.ok(liveId > 1, `Expected seeded id > 1, got ${liveId}`);

    // Multi-step jump back 2 entries onto the dead pre-reload layer (id 1):
    // must pop the live layer AND skip past the dead entry to base (index 0).
    env.pressBack();
    env.pressBack();
    await env.flush();
    assert.equal(popped, 1);
    assert.equal(env.index, 0);
    assert.equal(env.url, 'http://localhost/#/');
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('backStack explicit orphan handoff works even when outgoing layer releases before incoming pushes', async () => {
  const env = installFakeWindow('http://localhost/#/books/putting/read', true);
  try {
    let notesPopped = 0;
    let fixPopped = 0;
    const releaseNotes = pushBackLayer(() => notesPopped++);

    // Outgoing drawer releases with { orphan: true } BEFORE incoming dialog pushes (effect order independent).
    releaseNotes({ orphan: true });
    const releaseFix = pushBackLayer(() => fixPopped++);
    await env.flush();

    // Incoming dialog stayed open (not killed by a queued history.back() from Notes).
    assert.equal(fixPopped, 0);
    assert.equal(notesPopped, 0);
    assert.equal(env.index, 2);

    // Closing the dialog via UI (Escape / Close) skips the orphaned Notes entry and lands cleanly on base.
    releaseFix();
    await env.flush();
    assert.equal(env.index, 0);
    assert.equal(env.state, null);

    // Repeat with Back button dismissal
    const releaseNotes2 = pushBackLayer(() => notesPopped++);
    releaseNotes2({ orphan: true });
    pushBackLayer(() => fixPopped++);
    await env.flush();
    assert.equal(fixPopped, 0);

    env.pressBack();
    await env.flush();
    assert.equal(fixPopped, 1);
    assert.equal(env.index, 0);
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('isCurrentBackLayerOrphaned distinguishes base, live layer, and orphaned layer entries', () => {
  const env = installFakeWindow('http://localhost/#/', true);
  try {
    assert.equal(isCurrentBackLayerOrphaned(), false);

    const release = pushBackLayer(() => {});
    assert.equal(isCurrentBackLayerOrphaned(), false);

    // Leaving the layer via orphan handoff marks the current entry orphaned
    release({ orphan: true });
    assert.equal(isCurrentBackLayerOrphaned(), true);
  } finally {
    env.restore();
  }
});
