import { describe, it, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import {
  _resetBackStackForTests,
  getCurrentBackLayerId,
  initBackStack,
  pushBackLayer,
} from '../src/lib/backStack.ts';
import { LeaveGuardController } from '../src/lib/leaveGuard.ts';

interface HistoryEntry {
  state: unknown;
  url: string;
}

function createFakeBrowser(initialEntries: HistoryEntry[]) {
  const entries: HistoryEntry[] = initialEntries.map((e) => ({ ...e }));
  let index = entries.length - 1;
  const popListeners: Array<() => void> = [];
  const beforeUnloadListeners: Array<(e: BeforeUnloadEvent) => void> = [];
  let pendingBackSteps = 0;
  let scheduled = false;

  const flushBacks = () => {
    scheduled = false;
    while (pendingBackSteps > 0) {
      pendingBackSteps--;
      if (index > 0) {
        index--;
        for (const fn of [...popListeners]) {
          fn();
        }
      }
    }
  };

  const fakeWindow = {
    location: {
      get href() {
        return entries[index].url;
      },
    },
    history: {
      get state() {
        return entries[index].state;
      },
      get length() {
        return entries.length;
      },
      pushState(state: unknown, _title: string, url?: string) {
        entries.length = index + 1;
        entries.push({ state, url: url ?? entries[index].url });
        index = entries.length - 1;
      },
      replaceState(state: unknown, _title: string, url?: string) {
        entries[index] = { state, url: url ?? entries[index].url };
      },
      back() {
        pendingBackSteps++;
        if (!scheduled) {
          scheduled = true;
          queueMicrotask(flushBacks);
        }
      },
    },
    addEventListener(type: string, fn: any) {
      if (type === 'popstate') popListeners.push(fn);
      if (type === 'beforeunload') beforeUnloadListeners.push(fn);
    },
    removeEventListener(type: string, fn: any) {
      const list = type === 'popstate' ? popListeners : type === 'beforeunload' ? beforeUnloadListeners : null;
      if (!list) return;
      const idx = list.indexOf(fn);
      if (idx >= 0) list.splice(idx, 1);
    },
  };

  const drain = async () => {
    for (let i = 0; i < 8; i++) {
      await Promise.resolve();
      if (scheduled) flushBacks();
      await new Promise((r) => setTimeout(r, 0));
    }
  };

  const fireBeforeUnload = () => {
    let prevented = false;
    let returnValue: unknown = undefined;
    const ev = {
      preventDefault() {
        prevented = true;
      },
      get returnValue() {
        return returnValue;
      },
      set returnValue(v: unknown) {
        returnValue = v;
      },
    } as unknown as BeforeUnloadEvent;
    for (const fn of [...beforeUnloadListeners]) fn(ev);
    return { prevented, returnValue, listenerCount: beforeUnloadListeners.length };
  };

  return {
    fakeWindow,
    entries,
    getIndex: () => index,
    getUrl: () => entries[index].url,
    getState: () => entries[index].state,
    drain,
    fireBeforeUnload,
  };
}

describe('LeaveGuardController', () => {
  const prevWindow = globalThis.window;

  beforeEach(() => {
    _resetBackStackForTests();
  });

  afterEach(() => {
    _resetBackStackForTests();
    (globalThis as any).window = prevWindow;
  });

  function setup(initialUrls = ['http://app/#/books/foo', 'http://app/#/books/foo/manage']) {
    const browser = createFakeBrowser(
      initialUrls.map((url, i) => ({ url, state: { __vvNav: i + 1 } }))
    );
    (globalThis as any).window = browser.fakeWindow;
    initBackStack();
    const guard = new LeaveGuardController({
      pushBackLayer,
      getLayerId: getCurrentBackLayerId,
    });
    let promptOpen = false;
    guard.onPromptChange((open) => {
      promptOpen = open;
    });
    return { browser, guard, isPromptOpen: () => promptOpen };
  }

  it('allows leaving immediately when clean and attaches no beforeunload or back layer', () => {
    const { browser, guard, isPromptOpen } = setup();
    let ran = false;
    guard.requestLeave(() => {
      ran = true;
    });
    assert.equal(ran, true);
    assert.equal(isPromptOpen(), false);
    assert.equal(getCurrentBackLayerId(), 0);
    assert.equal(browser.fireBeforeUnload().listenerCount, 0);
  });

  it('arms beforeunload and back sentinel while dirty, and clears both on Save/Discard', async () => {
    const { browser, guard } = setup();
    const id = guard.createId('book');
    guard.setDirty(id, true);

    assert.equal(guard.isDirty(), true);
    assert.ok(getCurrentBackLayerId() > 0);
    const bu = browser.fireBeforeUnload();
    assert.equal(bu.prevented, true);
    assert.equal(bu.returnValue, '');

    // Clearing dirty (Save or Discard) pops the sentinel back to the base entry.
    guard.setDirty(id, false);
    await browser.drain();

    assert.equal(guard.isDirty(), false);
    assert.equal(getCurrentBackLayerId(), 0);
    assert.equal(browser.getIndex(), 1);
    assert.equal(browser.fireBeforeUnload().listenerCount, 0);
  });

  it('guards in-app navigation: Keep editing keeps history and draft intact; Leave runs action in one step', async () => {
    const { browser, guard, isPromptOpen } = setup();
    const id = guard.createId('book');
    guard.setDirty(id, true);
    const sentinelId = getCurrentBackLayerId();
    const beforeLen = browser.entries.length;
    const beforeIdx = browser.getIndex();

    let navigated = false;
    guard.requestLeave(() => {
      navigated = true;
    });
    assert.equal(isPromptOpen(), true);
    assert.equal(navigated, false);

    // Keep editing
    guard.cancelPrompt();
    await browser.drain();
    assert.equal(isPromptOpen(), false);
    assert.equal(navigated, false);
    assert.equal(guard.isDirty(), true);
    assert.equal(browser.getIndex(), beforeIdx);
    assert.equal(getCurrentBackLayerId(), sentinelId);

    // Now try again and Leave
    guard.requestLeave(() => {
      navigated = true;
    });
    assert.equal(isPromptOpen(), true);
    guard.prepareConfirmLeave();
    guard.finishConfirmLeave();
    await browser.drain();

    assert.equal(isPromptOpen(), false);
    assert.equal(navigated, true);
    assert.equal(guard.isDirty(), false);
    assert.equal(getCurrentBackLayerId(), 0);
    assert.equal(browser.getIndex(), 1); // landed cleanly on Entry 2 before action runs
    assert.ok(beforeLen >= 3);
  });

  it('guards browser Back: Keep editing re-arms sentinel with unchanged history; Leave steps back once', async () => {
    const { browser, guard, isPromptOpen } = setup();
    const id = guard.createId('series');
    guard.setDirty(id, true);
    const lenWithSentinel = browser.entries.length;

    // Browser Back pops sentinel and opens prompt
    browser.fakeWindow.history.back();
    await browser.drain();
    assert.equal(isPromptOpen(), true);
    assert.equal(browser.getUrl(), 'http://app/#/books/foo/manage');

    // Keep editing -> re-arms sentinel, still on manage page, history length unchanged
    guard.cancelPrompt();
    await browser.drain();
    assert.equal(isPromptOpen(), false);
    assert.equal(guard.isDirty(), true);
    assert.equal(browser.getUrl(), 'http://app/#/books/foo/manage');
    assert.equal(browser.entries.length, lenWithSentinel);
    assert.ok(getCurrentBackLayerId() > 0);

    // Browser Back again -> open prompt -> press Browser Back ON prompt (acts as Keep editing)
    browser.fakeWindow.history.back();
    await browser.drain();
    assert.equal(isPromptOpen(), true);

    browser.fakeWindow.history.back();
    await browser.drain();
    assert.equal(isPromptOpen(), false);
    assert.equal(guard.isDirty(), true);
    assert.equal(browser.getUrl(), 'http://app/#/books/foo/manage');
    assert.ok(getCurrentBackLayerId() > 0);

    // Browser Back a third time -> Leave -> steps back to Entry 1 (/books/foo) in one step
    browser.fakeWindow.history.back();
    await browser.drain();
    assert.equal(isPromptOpen(), true);

    guard.prepareConfirmLeave();
    guard.finishConfirmLeave();
    await browser.drain();
    assert.equal(isPromptOpen(), false);
    assert.equal(browser.getIndex(), 0);
    assert.equal(browser.getUrl(), 'http://app/#/books/foo');
    assert.equal(getCurrentBackLayerId(), 0);
  });

  it('does not prompt when a draft goes clean and dirty again before the sentinel has popped', async () => {
    const { browser, guard, isPromptOpen } = setup();
    const id = guard.createId('book');
    guard.setDirty(id, true);
    guard.setDirty(id, false);
    guard.setDirty(id, true);
    await browser.drain();

    assert.equal(isPromptOpen(), false);
    assert.equal(guard.isDirty(), true);
    assert.ok(getCurrentBackLayerId() > 0);
    assert.equal(browser.getIndex(), 2);
    assert.equal(browser.fireBeforeUnload().prevented, true);
  });

  it('closes the prompt when the draft is gone while it is open', async () => {
    const { browser, guard, isPromptOpen } = setup();
    const id = guard.createId('book');
    guard.setDirty(id, true);
    let ran = false;
    guard.requestLeave(() => {
      ran = true;
    });
    assert.equal(isPromptOpen(), true);

    guard.unregister(id);
    await browser.drain();

    assert.equal(isPromptOpen(), false);
    assert.equal(ran, false);
    assert.equal(getCurrentBackLayerId(), 0);
    assert.equal(browser.getIndex(), 1);
    assert.equal(browser.fireBeforeUnload().listenerCount, 0);
  });

  it('closes only an open dialog on Back while keeping the dirty page guarded', async () => {
    const { browser, guard, isPromptOpen } = setup();
    const id = guard.createId('audio');
    guard.setDirty(id, true);

    let dialogOpen = true;
    const releaseDialog = pushBackLayer(() => {
      dialogOpen = false;
    });

    // First Back closes ONLY the dialog
    browser.fakeWindow.history.back();
    await browser.drain();
    assert.equal(dialogOpen, false);
    assert.equal(isPromptOpen(), false);
    assert.equal(guard.isDirty(), true);
    assert.ok(getCurrentBackLayerId() > 0);
    releaseDialog();

    // Second Back triggers leave guard
    browser.fakeWindow.history.back();
    await browser.drain();
    assert.equal(isPromptOpen(), true);
  });

  it('unwinds a stacked AudioChapters choosing layer cleanly when leaving on browser Back', async () => {
    const { browser, guard, isPromptOpen } = setup();
    let choosing = true;
    let releaseChoosing: (() => void) | null = pushBackLayer(() => {
      choosing = false;
    });

    const id = guard.createId('chapters');
    guard.setDirty(id, true, () => {
      choosing = false;
      releaseChoosing?.();
      releaseChoosing = null;
    });

    // Back pops leave sentinel -> opens prompt
    browser.fakeWindow.history.back();
    await browser.drain();
    assert.equal(isPromptOpen(), true);
    assert.equal(choosing, true);

    // Confirm Leave -> discards choosing (orphans L_choose), skips it, lands on /books/foo
    guard.prepareConfirmLeave();
    guard.finishConfirmLeave();
    await browser.drain();

    assert.equal(choosing, false);
    assert.equal(browser.getIndex(), 0);
    assert.equal(browser.getUrl(), 'http://app/#/books/foo');
    assert.equal(getCurrentBackLayerId(), 0);
  });

  it('handles ManageSheet handoff to Leave prompt without self-closing', async () => {
    const { browser, guard, isPromptOpen } = setup();
    const id = guard.createId('book');
    guard.setDirty(id, true);

    // ManageSheet opens on top of dirty page
    const releaseManage = pushBackLayer(() => {});

    // ManageSheet clicks Choose books -> closes sheet AND calls requestLeave in same tick
    let wentToShelf = false;
    guard.requestLeave(() => {
      wentToShelf = true;
    });
    // Sheet releases its back layer AFTER requestLeave pushed L_confirm
    releaseManage();
    await browser.drain();

    assert.equal(isPromptOpen(), true);
    assert.equal(wentToShelf, false);

    // Confirm Leave -> skips orphaned ManageSheet + sentinel, lands on base entry and runs action
    guard.prepareConfirmLeave();
    guard.finishConfirmLeave();
    await browser.drain();

    assert.equal(wentToShelf, true);
    assert.equal(browser.getIndex(), 1);
    assert.equal(getCurrentBackLayerId(), 0);
  });

  it('keeps guard armed when one of two drafts clears or a Save fails, and clears on delete exit', async () => {
    const { browser, guard, isPromptOpen } = setup();
    const audioId = guard.createId('audio');
    const chaptersId = guard.createId('chapters');

    guard.setDirty(audioId, true);
    guard.setDirty(chaptersId, true);
    assert.equal(guard.isDirty(), true);

    // Clearing chapters keeps audio dirty -> guard stays armed
    guard.setDirty(chaptersId, false);
    await browser.drain();
    assert.equal(guard.isDirty(), true);
    assert.ok(getCurrentBackLayerId() > 0);
    assert.equal(browser.fireBeforeUnload().prevented, true);

    // Failed save leaves audioId dirty -> still prompts
    let left = false;
    guard.requestLeave(() => {
      left = true;
    });
    assert.equal(isPromptOpen(), true);
    guard.cancelPrompt();
    await browser.drain();
    assert.equal(left, false);
    assert.equal(guard.isDirty(), true);

    // Programmatic exit after successful delete clears everything cleanly without prompt
    guard.clearAllForProgrammaticExit();
    await browser.drain();
    assert.equal(guard.isDirty(), false);
    assert.equal(getCurrentBackLayerId(), 0);
    assert.equal(browser.fireBeforeUnload().listenerCount, 0);
  });
});
