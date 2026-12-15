/**
 * Shared single-sound audio preview player for Narration & audio (AudioVoice,
 * CompareVoicesDialog) and Narration studio (StudioScreen, PronunciationFixForm).
 *
 * Guarantees at most one preview is preparing or playing at a time, discards
 * stale responses when a newer request starts or the caller stops/destroys,
 * revokes any owned blob: URLs on destroy, and notifies callers when a cached
 * server preview fails to play (e.g. pruned on disk) so it is forgotten.
 */

export interface PreviewLoadResult {
  audio_url: string;
  phonemes?: string;
}

export interface PlayUrlOptions {
  phonemes?: string;
  playbackError?: string;
  blockedError?: string;
}

export interface PlayOptions<T extends PreviewLoadResult> extends PlayUrlOptions {
  onLoaded?: (res: T, isCurrent: boolean) => void;
  checkStillActive?: () => boolean;
  formatError?: (err: unknown) => string;
}

export interface AudioPreviewController {
  readonly loadingKey: string;
  readonly playingKey: string;
  readonly activeKey: string;
  readonly activeUrl: string;
  readonly activePhonemes: string;
  readonly errorKey: string;
  readonly errorMessage: string;
  isLoading: (key: string) => boolean;
  isPlaying: (key: string) => boolean;
  errorFor: (key: string) => string;
  playUrl: (key: string, url: string, opts?: PlayUrlOptions) => Promise<void>;
  play: <T extends PreviewLoadResult>(
    key: string,
    load: () => Promise<T>,
    opts?: PlayOptions<T>
  ) => Promise<void>;
  stop: () => void;
  clearError: () => void;
  destroy: () => void;
}

export function createAudioPreviewPlayer(options?: {
  defaultLoadError?: string;
  defaultPlaybackError?: string;
  defaultBlockedError?: string;
  onAudioError?: (url: string, key: string) => void;
}): AudioPreviewController {
  const defaultLoadError = options?.defaultLoadError ?? 'Couldn’t make a preview.';
  const defaultPlaybackError = options?.defaultPlaybackError ?? 'Couldn’t play the preview. Try again.';
  const defaultBlockedError =
    options?.defaultBlockedError ?? 'Playback was blocked by the browser. Try again.';

  let loadingKey = $state('');
  let playingKey = $state('');
  let activeKey = $state('');
  let activeUrl = $state('');
  let activePhonemes = $state('');
  let errorKey = $state('');
  let errorMessage = $state('');

  let audio: HTMLAudioElement | null = null;
  let elKey = '';
  let currentPlaybackError = defaultPlaybackError;
  let reqSeq = 0;
  let destroyed = false;
  let ownedBlobUrls: string[] = [];

  function handlePlay() {
    if (!destroyed && elKey) {
      playingKey = elKey;
    }
  }

  function handlePauseOrEnd() {
    if (!destroyed && elKey && playingKey === elKey) {
      playingKey = '';
    }
  }

  function handleError() {
    if (destroyed) return;
    const failedUrl = activeUrl;
    const failedKey = elKey || activeKey;
    playingKey = '';
    if (!failedUrl || !failedKey) return;
    activeUrl = '';
    activeKey = '';
    activePhonemes = '';
    elKey = '';
    errorKey = failedKey;
    errorMessage = currentPlaybackError;
    options?.onAudioError?.(failedUrl, failedKey);
  }

  function ensureAudio(): HTMLAudioElement | null {
    if (destroyed || typeof Audio === 'undefined') return null;
    if (!audio) {
      audio = new Audio();
      audio.preload = 'auto';
      audio.addEventListener('play', handlePlay);
      audio.addEventListener('pause', handlePauseOrEnd);
      audio.addEventListener('ended', handlePauseOrEnd);
      audio.addEventListener('error', handleError);
    }
    return audio;
  }

  function pauseElementOnly() {
    elKey = '';
    playingKey = '';
    if (audio) {
      try {
        audio.pause();
        audio.currentTime = 0;
      } catch {}
    }
  }

  async function startElement(
    seq: number,
    key: string,
    url: string,
    opts?: PlayUrlOptions
  ): Promise<void> {
    const el = ensureAudio();
    if (!el || seq !== reqSeq || destroyed) return;

    const urlChanged = activeUrl !== url;
    elKey = key;
    activeKey = key;
    activeUrl = url;
    activePhonemes = opts?.phonemes || '';
    currentPlaybackError = opts?.playbackError || defaultPlaybackError;

    if (urlChanged) {
      el.src = url;
      el.load();
    } else {
      try {
        el.currentTime = 0;
      } catch {}
    }

    try {
      await el.play();
    } catch {
      if (seq === reqSeq && !destroyed && !errorKey) {
        playingKey = '';
        errorKey = key;
        errorMessage = opts?.blockedError || defaultBlockedError;
      }
    }
  }

  function stop() {
    reqSeq++;
    loadingKey = '';
    pauseElementOnly();
  }

  function clearError() {
    errorKey = '';
    errorMessage = '';
  }

  async function playUrl(key: string, url: string, opts?: PlayUrlOptions): Promise<void> {
    if (destroyed) return;
    const seq = ++reqSeq;
    loadingKey = '';
    errorKey = '';
    errorMessage = '';
    pauseElementOnly();
    await startElement(seq, key, url, opts);
  }

  async function play<T extends PreviewLoadResult>(
    key: string,
    load: () => Promise<T>,
    opts?: PlayOptions<T>
  ): Promise<void> {
    if (destroyed) return;
    const seq = ++reqSeq;
    pauseElementOnly();
    errorKey = '';
    errorMessage = '';
    loadingKey = key;

    try {
      const res = await load();
      if (res.audio_url && res.audio_url.startsWith('blob:')) {
        ownedBlobUrls.push(res.audio_url);
      }
      const isCurrent =
        seq === reqSeq && !destroyed && (!opts?.checkStillActive || opts.checkStillActive());
      opts?.onLoaded?.(res, isCurrent);
      if (!isCurrent) {
        if (seq === reqSeq && !destroyed) loadingKey = '';
        return;
      }
      loadingKey = '';
      await startElement(seq, key, res.audio_url, {
        ...opts,
        phonemes: opts?.phonemes ?? res.phonemes,
      });
    } catch (err: unknown) {
      if (seq !== reqSeq || destroyed) return;
      loadingKey = '';
      errorKey = key;
      errorMessage = opts?.formatError ? opts.formatError(err) : defaultLoadError;
    }
  }

  function destroy() {
    destroyed = true;
    stop();
    activeKey = '';
    activeUrl = '';
    activePhonemes = '';
    errorKey = '';
    errorMessage = '';
    if (audio) {
      audio.removeEventListener('play', handlePlay);
      audio.removeEventListener('pause', handlePauseOrEnd);
      audio.removeEventListener('ended', handlePauseOrEnd);
      audio.removeEventListener('error', handleError);
      try {
        audio.removeAttribute('src');
        audio.load();
      } catch {}
      audio = null;
    }
    for (const url of ownedBlobUrls) {
      try {
        URL.revokeObjectURL(url);
      } catch {}
    }
    ownedBlobUrls = [];
  }

  return {
    get loadingKey() {
      return loadingKey;
    },
    get playingKey() {
      return playingKey;
    },
    get activeKey() {
      return activeKey;
    },
    get activeUrl() {
      return activeUrl;
    },
    get activePhonemes() {
      return activePhonemes;
    },
    get errorKey() {
      return errorKey;
    },
    get errorMessage() {
      return errorMessage;
    },
    isLoading: (key: string) => loadingKey === key,
    isPlaying: (key: string) => playingKey === key,
    errorFor: (key: string) => (errorKey === key ? errorMessage : ''),
    playUrl,
    play,
    stop,
    clearError,
    destroy,
  };
}
