import { computeSleepFadeVolume, type SleepMode } from './player';

export interface SleepTimerOptions {
  isPlaying: () => boolean;
  onVolume: (volume: number) => void;
  onExpire: () => void;
  onNotify?: (msg: string) => void;
}

export interface SleepTimerController {
  readonly mode: SleepMode;
  readonly remainingSec: number;
  readonly active: boolean;
  setMinutes: (mins: number) => void;
  extend: (mins?: number) => void;
  setEndOfChapter: () => void;
  clear: (restoreVolume?: boolean) => void;
  /** Returns true if end-of-chapter sleep was armed and handled the stop. */
  consumeChapterEnd: () => boolean;
  destroy: () => void;
}

export function createSleepTimer(opts: SleepTimerOptions): SleepTimerController {
  let mode = $state<SleepMode>('off');
  let endsAt = $state(0);
  let remainingSec = $state(0);
  let interval: ReturnType<typeof setInterval> | null = null;

  function stopInterval() {
    if (interval !== null) {
      clearInterval(interval);
      interval = null;
    }
  }

  function clear(restoreVolume = true) {
    stopInterval();
    mode = 'off';
    endsAt = 0;
    remainingSec = 0;
    if (restoreVolume) {
      opts.onVolume(1);
    }
  }

  function startTick() {
    stopInterval();
    interval = setInterval(() => {
      if (mode !== 'timed') {
        clear(true);
        return;
      }
      const remMs = endsAt - Date.now();
      remainingSec = Math.max(0, Math.ceil(remMs / 1000));
      if (opts.isPlaying() && remMs > 0) {
        opts.onVolume(computeSleepFadeVolume(remMs));
      }
      if (remMs <= 0) {
        stopInterval();
        mode = 'off';
        endsAt = 0;
        remainingSec = 0;
        opts.onExpire();
        opts.onVolume(1);
        opts.onNotify?.('Sleep timer finished — playback paused');
      }
    }, 400);
  }

  function setMinutes(mins: number) {
    clear(true);
    if (!Number.isFinite(mins) || mins <= 0) return;
    mode = 'timed';
    endsAt = Date.now() + mins * 60_000;
    remainingSec = Math.round(mins * 60);
    startTick();
    opts.onNotify?.(`Sleep timer set for ${mins} min`);
  }

  function extend(mins = 5) {
    if (mode !== 'timed') {
      setMinutes(mins);
      return;
    }
    const now = Date.now();
    endsAt = Math.max(now, endsAt) + mins * 60_000;
    remainingSec = Math.max(1, Math.ceil((endsAt - now) / 1000));
    opts.onVolume(1);
    opts.onNotify?.(`Added +${mins} min to sleep timer`);
  }

  function setEndOfChapter() {
    clear(true);
    mode = 'chapter';
    opts.onNotify?.('Sleep timer: will stop at end of chapter');
  }

  function consumeChapterEnd(): boolean {
    if (mode !== 'chapter') return false;
    clear(true);
    opts.onNotify?.('Sleep timer stopped at end of chapter');
    return true;
  }

  function destroy() {
    stopInterval();
  }

  return {
    get mode() {
      return mode;
    },
    get remainingSec() {
      return remainingSec;
    },
    get active() {
      return mode !== 'off';
    },
    setMinutes,
    extend,
    setEndOfChapter,
    clear,
    consumeChapterEnd,
    destroy,
  };
}
