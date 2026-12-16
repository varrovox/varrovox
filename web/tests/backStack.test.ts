import test from 'node:test';
import assert from 'node:assert/strict';

import { createBackStack, type BackStack } from '../src/lib/backStack.ts';

interface HistoryEntry {
  state: any;
  url: string;
}

function installFakeWindow(initialUrl = 'http://localhost/#/books/galaxy-in-flames', asyncBack = false) {
  const entries: HistoryEntry[] = [{ state: null, url: initialUrl }];
  let index = 0;
  const listeners = new Map<string, Set<() => void>>();
  const pendingPops: Array<() => void> = [];
  const stacks: BackStack[] = [];

  const emitPopState = () => {
    for (const fn of [...(listeners.get('popstate') || [])]) {
      fn();
    }
  };

  const stepBack = () => {
    if (index <= 0) return;
    index--;
    fakeWindow.location.href = entries[index].url;
    if (asyncBack) {
      pendingPops.push(emitPopState);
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

  const newSession = (): BackStack => {
    for (const s of stacks) s.destroy();
    stacks.length = 0;
    const next = createBackStack();
    stacks.push(next);
    return next;
  };

  const initialStack = newSession();

  return {
    get stack() {
      return stacks[stacks.length - 1] ?? initialStack;
    },
    get index() {
      return index;
    },
    get state() {
      return fakeWindow.history.state;
    },
    get url() {
      return fakeWindow.location.href;
    },
    navigateRoute(url: string) {
      fakeWindow.history.pushState(null, '', url);
    },
    pressBack() {
      stepBack();
    },
    reload() {
      return newSession();
    },
    flush() {
      let steps = 0;
      while (pendingPops.length > 0) {
        if (++steps > 100) throw new Error('popstate queue did not settle');
        const next = pendingPops.shift()!;
        next();
      }
    },
    restore() {
      for (const s of stacks) s.destroy();
      stacks.length = 0;
      if (prevWindow === undefined) delete (globalThis as any).window;
      else (globalThis as any).window = prevWindow;
    },
  };
}

test('backStack handles plain push and pop cleanly', () => {
  const env = installFakeWindow();
  try {
    let popped = 0;
    env.stack.pushBackLayer(() => popped++);
    assert.equal(env.index, 1);
    assert.ok(env.stack.getCurrentBackLayerId() > 0);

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
    const release = env.stack.pushBackLayer(() => popped++);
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

test('backStack skips orphaned layer entries after sheet-to-drawer or sheet-to-confirm handoff', () => {
  for (const asyncBack of [false, true]) {
    const env = installFakeWindow('http://localhost/#/', asyncBack);
    try {
      let poppedA = 0;
      let poppedB = 0;
      const releaseA = env.stack.pushBackLayer(() => poppedA++);
      env.stack.pushBackLayer(() => poppedB++);

      // Sheet A hands off to drawer/confirm B: B is on top when A releases.
      releaseA();
      assert.equal(env.index, 2);
      assert.ok(env.stack.getCurrentBackLayerId() > 0);

      // One Back closes B and skips the orphaned entry for A to land on base.
      env.pressBack();
      env.flush();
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
    env.stack.pushBackLayer(() => poppedA++);
    env.stack.pushBackLayer(() => poppedB++);

    env.pressBack();
    assert.equal(poppedB, 1);
    assert.equal(poppedA, 0);
    assert.equal(env.index, 1);
    assert.ok(env.stack.getCurrentBackLayerId() > 0);

    env.pressBack();
    assert.equal(poppedA, 1);
    assert.equal(env.index, 0);
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('backStack skips orphaned layer when returning from a route pushed above it', () => {
  for (const asyncBack of [false, true]) {
    const env = installFakeWindow('http://localhost/#/books/galaxy-in-flames', asyncBack);
    try {
      let poppedSheet = 0;
      const releaseSheet = env.stack.pushBackLayer(() => poppedSheet++);

      // Sheet closes and navigates to classic manage route.
      env.navigateRoute('http://localhost/#/books/galaxy-in-flames/manage');
      releaseSheet();
      assert.equal(env.index, 2);
      assert.equal(env.state, null);
      assert.equal(env.url, 'http://localhost/#/books/galaxy-in-flames/manage');

      // One Back returns to the book page with history.state === null (no dead entry left).
      env.pressBack();
      env.flush();
      assert.equal(poppedSheet, 0);
      assert.equal(env.index, 0);
      assert.equal(env.state, null);
      assert.equal(env.url, 'http://localhost/#/books/galaxy-in-flames');
    } finally {
      env.restore();
    }
  }
});

test('backStack does not double-back when B.onPop synchronously releases A', () => {
  const env = installFakeWindow('http://localhost/#/prev', true);
  try {
    env.navigateRoute('http://localhost/#/');
    let releaseA: () => void = () => {};
    releaseA = env.stack.pushBackLayer(() => {});
    env.stack.pushBackLayer(() => {
      releaseA();
    });

    env.pressBack();
    env.flush();
    assert.equal(env.index, 1);
    assert.equal(env.url, 'http://localhost/#/');
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('backStack seeds ids above any existing history.state layer id after reload', () => {
  const env = installFakeWindow('http://localhost/#/books/galaxy-in-flames', true);
  try {
    // Simulate a previous page load leaving a layer on top of base before reload.
    env.stack.pushBackLayer(() => {});
    const reloaded = env.reload();

    let popped = 0;
    reloaded.pushBackLayer(() => popped++);

    // One Back closes the new sheet AND skips the orphaned reload entry to land on base.
    env.pressBack();
    env.flush();
    assert.equal(popped, 1);
    assert.equal(env.index, 0);
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('init skips an orphaned layer entry left below before a reload without any pushBackLayer', () => {
  const env = installFakeWindow('http://localhost/#/', true);
  try {
    // Previous page load pushed a search layer on '/' then navigated to '/books/a', then reloaded on '/books/a'.
    env.stack.pushBackLayer(() => {});
    env.navigateRoute('http://localhost/#/books/a');
    const reloaded = env.reload();

    // New page load calls init() at startup (no pushBackLayer yet).
    reloaded.init();

    // One Back from '/books/a' lands on the orphaned layer entry and immediately skips it to base (index 0).
    env.pressBack();
    env.flush();
    assert.equal(env.index, 0);
    assert.equal(env.url, 'http://localhost/#/');
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('init seeds nextId above dead pre-reload layer ids so multi-step jump closes live layer and skips dead entry', () => {
  const env = installFakeWindow('http://localhost/#/', true);
  try {
    // Earlier page load left a dead layer below '/books/a'.
    env.stack.pushBackLayer(() => {});
    env.navigateRoute('http://localhost/#/books/a');
    const reloaded = env.reload();

    // New page load initializes backStack and opens a live sheet on '/books/a'.
    reloaded.init();
    let popped = 0;
    reloaded.pushBackLayer(() => popped++);

    // Multi-step jump back 2 entries onto the dead pre-reload layer:
    // must pop the live layer AND skip past the dead entry to base (index 0).
    env.pressBack();
    env.pressBack();
    env.flush();
    assert.equal(popped, 1);
    assert.equal(env.index, 0);
    assert.equal(env.url, 'http://localhost/#/');
    assert.equal(env.state, null);
  } finally {
    env.restore();
  }
});

test('backStack explicit orphan handoff works even when outgoing layer releases before incoming pushes', () => {
  const env = installFakeWindow('http://localhost/#/books/putting/read', true);
  try {
    let notesPopped = 0;
    let fixPopped = 0;
    const releaseNotes = env.stack.pushBackLayer(() => notesPopped++);

    // Outgoing drawer releases with { orphan: true } BEFORE incoming dialog pushes (effect order independent).
    releaseNotes({ orphan: true });
    const releaseFix = env.stack.pushBackLayer(() => fixPopped++);
    env.flush();

    // Incoming dialog stayed open (not killed by a queued history.back() from Notes).
    assert.equal(fixPopped, 0);
    assert.equal(notesPopped, 0);
    assert.equal(env.index, 2);

    // Closing the dialog via UI (Escape / Close) skips the orphaned Notes entry and lands cleanly on base.
    releaseFix();
    env.flush();
    assert.equal(env.index, 0);
    assert.equal(env.state, null);

    // Repeat with Back button dismissal
    const releaseNotes2 = env.stack.pushBackLayer(() => notesPopped++);
    releaseNotes2({ orphan: true });
    env.stack.pushBackLayer(() => fixPopped++);
    env.flush();
    assert.equal(fixPopped, 0);

    env.pressBack();
    env.flush();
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
    assert.equal(env.stack.isCurrentBackLayerOrphaned(), false);

    const release = env.stack.pushBackLayer(() => {});
    assert.equal(env.stack.isCurrentBackLayerOrphaned(), false);

    // Leaving the layer via orphan handoff marks the current entry orphaned
    release({ orphan: true });
    assert.equal(env.stack.isCurrentBackLayerOrphaned(), true);
  } finally {
    env.restore();
  }
});
