/* Varrovox landing site interactions (zero external dependencies) */
(() => {
  'use strict';

  // Exact synthesis-time pred_dur sentence timings for assets/demo-passage.mp3
  const TIMINGS = [
    { id: 'p001-s0001', startMs: 238, endMs: 4850 },
    { id: 'p001-s0002', startMs: 4862, endMs: 10688 },
    { id: 'p001-s0003', startMs: 10688, endMs: 17112 },
    { id: 'p001-s0004', startMs: 17112, endMs: 22550 },
  ];
  const TOTAL_MS = 22575;
  const HIGHLIGHT_LEAD_MS = 60;
  const SEEK_PREROLL_MS = 180;
  const PREV_RESTART_MS = 2000;

  const readerDemo = document.getElementById('reader-demo');
  const passageAudio = document.getElementById('passage-audio');
  const clipBefore = document.getElementById('clip-before');
  const clipAfter = document.getElementById('clip-after');
  const playButtons = [
    { btn: document.getElementById('play-toggle'), icon: document.getElementById('play-icon') },
    { btn: document.getElementById('mobile-play-toggle'), icon: document.getElementById('mobile-play-icon') },
  ].filter((item) => item.btn && item.icon);
  const prevBtn = document.getElementById('prev-sentence');
  const nextBtn = document.getElementById('next-sentence');
  const scrubber = document.getElementById('scrubber');
  const scrubberFill = document.getElementById('scrubber-fill');
  const timeReadout = document.getElementById('time-readout');
  const transportStatus = document.getElementById('transport-status');
  const fixPanel = document.getElementById('fix-panel');
  const fixToggle = document.getElementById('fix-toggle');
  const wordFixBtn = document.getElementById('word-fix-btn');
  const copyFeedback = document.getElementById('copy-feedback');
  const sentenceEls = Array.from(document.querySelectorAll('.reader-sentence'));
  const themeButtons = Array.from(document.querySelectorAll('.theme-btn'));
  const clipButtons = Array.from(document.querySelectorAll('[data-clip]'));

  let activeIndex = 0;
  let rafId = 0;
  let isScrubbing = false;
  let seekGuard = null; // Holds target sentence during SEEK_PREROLL_MS silence lead-in
  let pendingSeekSec = null; // Deferred seek for Safari/iOS when clicked before HAVE_METADATA

  const PLAY_SVG = '<polygon points="7 4.5 19 12 7 19.5 7 4.5" />';
  const PAUSE_SVG = '<path d="M9 5v14" /><path d="M15 5v14" />';
  const STOP_SVG = '<rect x="6.5" y="6.5" width="11" height="11" rx="1.5" />';

  function prefersReducedMotion() {
    return Boolean(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  }

  function formatTime(ms) {
    const totalSec = Math.max(0, Math.round(ms / 1000));
    const m = Math.floor(totalSec / 60);
    const s = totalSec % 60;
    return `${m}:${String(s).padStart(2, '0')}`;
  }

  function defaultClipLabel(kind) {
    return kind === 'before' ? 'Play before' : 'Play after';
  }

  function stopClips() {
    for (const audio of [clipBefore, clipAfter]) {
      if (audio && !audio.paused) {
        audio.pause();
        audio.currentTime = 0;
      }
    }
    for (const btn of clipButtons) {
      btn.setAttribute('aria-pressed', 'false');
      const icon = btn.querySelector('svg');
      if (icon) icon.innerHTML = PLAY_SVG;
      const label = btn.querySelector('span');
      if (label) label.textContent = defaultClipLabel(btn.dataset.clip);
    }
  }

  function setPlayButtonState(playing) {
    for (const { btn, icon } of playButtons) {
      btn.setAttribute('aria-label', playing ? 'Pause passage' : 'Play passage');
      icon.innerHTML = playing ? PAUSE_SVG : PLAY_SVG;
    }
  }

  function setActiveSentence(idx, announce = true) {
    activeIndex = Math.max(0, Math.min(TIMINGS.length - 1, idx));
    sentenceEls.forEach((el, i) => {
      const isCurrent = i === activeIndex;
      el.classList.toggle('is-active', isCurrent);
      if (isCurrent) {
        el.setAttribute('aria-current', 'true');
      } else {
        el.removeAttribute('aria-current');
      }
    });
    if (announce && transportStatus) {
      transportStatus.textContent = `Sentence ${activeIndex + 1} of ${TIMINGS.length}`;
    }
  }

  function getDurationMs() {
    return passageAudio && Number.isFinite(passageAudio.duration) && passageAudio.duration > 0
      ? passageAudio.duration * 1000
      : TOTAL_MS;
  }

  function updateProgressUI(ms, fromScrub = false) {
    const dur = getDurationMs();
    const clamped = Math.max(0, Math.min(dur, ms));
    const pct = dur > 0 ? (clamped / dur) * 100 : 0;
    const curText = formatTime(clamped);
    const durText = formatTime(dur);

    if (scrubber) {
      scrubber.max = String(Math.round(dur));
      if (!fromScrub) {
        scrubber.value = String(Math.round(clamped));
      }
      scrubber.setAttribute('aria-valuetext', `${curText} of ${durText}`);
    }
    if (scrubberFill) {
      scrubberFill.style.width = `${pct.toFixed(2)}%`;
    }
    if (timeReadout) {
      timeReadout.textContent = `${curText} / ${durText}`;
    }
  }

  function indexForTime(ms) {
    const probe = ms + HIGHLIGHT_LEAD_MS;
    for (let i = TIMINGS.length - 1; i >= 0; i--) {
      if (probe >= TIMINGS[i].startMs) return i;
    }
    return 0;
  }

  function tick() {
    if (!passageAudio || passageAudio.paused) {
      rafId = 0;
      return;
    }
    if (!isScrubbing) {
      const ms = passageAudio.currentTime * 1000;
      if (seekGuard) {
        const reachedTarget = ms + HIGHLIGHT_LEAD_MS >= seekGuard.targetStartMs;
        const jumpedAway = ms < seekGuard.minMs;
        const expired = performance.now() > seekGuard.untilPerfMs;
        if (reachedTarget || jumpedAway || expired) {
          seekGuard = null;
        }
      }
      if (seekGuard) {
        updateProgressUI(Math.max(ms, seekGuard.targetStartMs), false);
        if (activeIndex !== seekGuard.idx) {
          setActiveSentence(seekGuard.idx, true);
        }
      } else {
        updateProgressUI(ms, false);
        const idx = indexForTime(ms);
        if (idx !== activeIndex) {
          setActiveSentence(idx, true);
        }
      }
    }
    rafId = requestAnimationFrame(tick);
  }

  function startPlayback() {
    if (!passageAudio) return;
    stopClips();
    if (passageAudio.ended || passageAudio.currentTime * 1000 >= getDurationMs() - 100) {
      seekGuard = null;
      passageAudio.currentTime = 0;
      setActiveSentence(0, true);
    }
    passageAudio.play().catch(() => {
      if (transportStatus) {
        transportStatus.textContent = 'Audio playback was blocked. Try again or check browser audio permissions.';
      }
    });
  }

  function togglePlayback() {
    if (!passageAudio) return;
    if (passageAudio.paused) {
      startPlayback();
    } else {
      passageAudio.pause();
    }
  }

  function applyPassageSeek(sec) {
    if (!passageAudio) return;
    if (passageAudio.readyState >= 1) {
      pendingSeekSec = null;
      passageAudio.currentTime = sec;
      return;
    }
    pendingSeekSec = sec;
    try {
      passageAudio.load();
    } catch {
      // Ignore if load() is not needed
    }
  }

  function seekToSentence(idx, autoplay) {
    const clamped = Math.max(0, Math.min(TIMINGS.length - 1, idx));
    const sentenceStartMs = TIMINGS[clamped].startMs;
    const targetMs = Math.max(0, sentenceStartMs - SEEK_PREROLL_MS);
    seekGuard =
      targetMs < sentenceStartMs
        ? {
            idx: clamped,
            targetStartMs: sentenceStartMs,
            minMs: Math.max(0, targetMs - 250),
            untilPerfMs: performance.now() + 2000,
          }
        : null;
    setActiveSentence(clamped, true);
    updateProgressUI(sentenceStartMs, false);
    if (passageAudio) {
      applyPassageSeek(targetMs / 1000);
      if (autoplay) {
        startPlayback();
      }
    }
  }

  if (passageAudio) {
    passageAudio.addEventListener('play', () => {
      setPlayButtonState(true);
      if (!rafId) rafId = requestAnimationFrame(tick);
    });
    passageAudio.addEventListener('pause', () => {
      setPlayButtonState(false);
      if (rafId) {
        cancelAnimationFrame(rafId);
        rafId = 0;
      }
    });
    passageAudio.addEventListener('ended', () => {
      seekGuard = null;
      setPlayButtonState(false);
      updateProgressUI(getDurationMs(), false);
      if (transportStatus) {
        transportStatus.textContent = 'End of passage';
      }
    });
    passageAudio.addEventListener('loadedmetadata', () => {
      if (pendingSeekSec !== null) {
        const target = pendingSeekSec;
        pendingSeekSec = null;
        try {
          passageAudio.currentTime = target;
        } catch {
          // Ignore range errors if browser rejects early seek
        }
      }
      if (!isScrubbing) {
        updateProgressUI(passageAudio.currentTime * 1000, false);
      }
    });
  }

  for (const { btn } of playButtons) {
    btn.addEventListener('click', togglePlayback);
  }

  if (prevBtn) {
    prevBtn.addEventListener('click', () => {
      const wasPlaying = passageAudio && !passageAudio.paused;
      const curMs = passageAudio ? passageAudio.currentTime * 1000 : 0;
      const sentenceStart = TIMINGS[activeIndex].startMs;
      if (curMs - sentenceStart > PREV_RESTART_MS) {
        seekToSentence(activeIndex, wasPlaying);
      } else {
        seekToSentence(activeIndex - 1, wasPlaying);
      }
    });
  }

  if (nextBtn) {
    nextBtn.addEventListener('click', () => {
      const wasPlaying = passageAudio && !passageAudio.paused;
      seekToSentence(activeIndex + 1, wasPlaying);
    });
  }

  if (scrubber) {
    const endScrub = () => {
      if (!isScrubbing) return;
      isScrubbing = false;
      const ms = Number(scrubber.value) || 0;
      if (passageAudio) {
        applyPassageSeek(ms / 1000);
      }
      updateProgressUI(ms, false);
      setActiveSentence(indexForTime(ms), true);
    };

    scrubber.addEventListener('pointerdown', () => {
      seekGuard = null;
      isScrubbing = true;
    });
    scrubber.addEventListener('input', () => {
      seekGuard = null;
      isScrubbing = true;
      const ms = Number(scrubber.value) || 0;
      updateProgressUI(ms, true);
      setActiveSentence(indexForTime(ms), false);
    });
    scrubber.addEventListener('change', endScrub);
    scrubber.addEventListener('pointerup', endScrub);
    scrubber.addEventListener('pointercancel', endScrub);
  }

  // Click-to-seek on sentences for pointer users (kept out of tab order so Miltiades button isn't nested)
  sentenceEls.forEach((el, idx) => {
    el.addEventListener('click', (event) => {
      if (event.target instanceof Element && event.target.closest('.word-fix-trigger')) {
        return;
      }
      seekToSentence(idx, true);
    });
  });

  // Tap-to-fix panel toggle & before/after audio clips
  function setFixPanelOpen(open) {
    if (!fixPanel) return;
    fixPanel.hidden = !open;
    if (fixToggle) {
      fixToggle.setAttribute('aria-expanded', String(open));
      const label = fixToggle.querySelector('span');
      if (label) label.textContent = open ? 'Hide pronunciation fix' : 'Hear pronunciation fix';
    }
    if (wordFixBtn) wordFixBtn.setAttribute('aria-expanded', String(open));
    if (open) {
      fixPanel.scrollIntoView({
        behavior: prefersReducedMotion() ? 'auto' : 'smooth',
        block: 'nearest',
      });
    } else {
      stopClips();
    }
  }

  if (fixToggle) {
    fixToggle.addEventListener('click', () => {
      setFixPanelOpen(fixPanel ? fixPanel.hidden : false);
    });
  }

  if (wordFixBtn) {
    wordFixBtn.addEventListener('click', (event) => {
      event.stopPropagation();
      setFixPanelOpen(fixPanel ? fixPanel.hidden : true);
    });
  }

  clipButtons.forEach((btn) => {
    btn.addEventListener('click', () => {
      const kind = btn.dataset.clip;
      const target = kind === 'before' ? clipBefore : clipAfter;
      if (!target) return;
      const wasPlaying = !target.paused;
      if (passageAudio && !passageAudio.paused) passageAudio.pause();
      stopClips();
      if (wasPlaying) return;

      btn.setAttribute('aria-pressed', 'true');
      const icon = btn.querySelector('svg');
      if (icon) icon.innerHTML = STOP_SVG;
      const label = btn.querySelector('span');
      if (label) label.textContent = 'Stop';
      target.currentTime = 0;
      target.play().catch(() => {
        stopClips();
        if (transportStatus) {
          transportStatus.textContent = 'Audio playback was blocked. Try again or check browser audio permissions.';
        }
      });
    });
  });

  [clipBefore, clipAfter].forEach((audio) => {
    if (!audio) return;
    audio.addEventListener('ended', stopClips);
  });

  // Reader theme switcher (defaults to system light/dark)
  function applyReaderTheme(theme) {
    if (!readerDemo) return;
    readerDemo.classList.remove('theme-light', 'theme-sepia', 'theme-dark');
    readerDemo.classList.add(`theme-${theme}`);
    themeButtons.forEach((btn) => {
      btn.setAttribute('aria-pressed', String(btn.dataset.theme === theme));
    });
  }

  const prefersDark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
  applyReaderTheme(prefersDark ? 'dark' : 'light');

  themeButtons.forEach((btn) => {
    btn.addEventListener('click', () => {
      if (btn.dataset.theme) applyReaderTheme(btn.dataset.theme);
    });
  });

  // Quick start hairline tabs (roving tabindex + arrow navigation)
  const tabs = Array.from(document.querySelectorAll('[role="tab"]'));
  const panels = Array.from(document.querySelectorAll('[role="tabpanel"]'));

  function selectTab(tab, focus = false) {
    tabs.forEach((t) => {
      const selected = t === tab;
      t.setAttribute('aria-selected', String(selected));
      t.tabIndex = selected ? 0 : -1;
    });
    panels.forEach((p) => {
      p.hidden = p.id !== tab.getAttribute('aria-controls');
    });
    if (focus) tab.focus();
  }

  tabs.forEach((tab, idx) => {
    tab.addEventListener('click', () => selectTab(tab));
    tab.addEventListener('keydown', (event) => {
      if (event.key === 'ArrowRight') {
        event.preventDefault();
        selectTab(tabs[(idx + 1) % tabs.length], true);
      } else if (event.key === 'ArrowLeft') {
        event.preventDefault();
        selectTab(tabs[(idx - 1 + tabs.length) % tabs.length], true);
      } else if (event.key === 'Home') {
        event.preventDefault();
        selectTab(tabs[0], true);
      } else if (event.key === 'End') {
        event.preventDefault();
        selectTab(tabs[tabs.length - 1], true);
      }
    });
  });

  // Copy buttons for code snippets with clear fallback feedback
  const copyButtons = Array.from(document.querySelectorAll('.copy-btn'));
  let feedbackTimer = 0;

  function showCopyFeedback(msg) {
    if (!copyFeedback) return;
    copyFeedback.textContent = msg;
    clearTimeout(feedbackTimer);
    feedbackTimer = window.setTimeout(() => {
      copyFeedback.textContent = '';
    }, 3000);
  }

  copyButtons.forEach((btn) => {
    let resetTimer = 0;
    btn.addEventListener('click', async () => {
      const targetId = btn.getAttribute('data-copy-target');
      const codeEl = targetId ? document.getElementById(targetId) : null;
      const text = codeEl ? codeEl.textContent || '' : '';
      if (!text) return;

      try {
        await navigator.clipboard.writeText(text);
        const span = btn.querySelector('span');
        if (span) span.textContent = 'Copied';
        showCopyFeedback('Snippet copied to clipboard.');
        clearTimeout(resetTimer);
        resetTimer = window.setTimeout(() => {
          if (span) span.textContent = 'Copy';
        }, 1800);
      } catch {
        const range = document.createRange();
        range.selectNodeContents(codeEl);
        const sel = window.getSelection();
        if (sel) {
          sel.removeAllRanges();
          sel.addRange(range);
        }
        showCopyFeedback('Snippet selected: press Cmd+C or Ctrl+C to copy.');
      }
    });
  });

  updateProgressUI(0, false);
})();
