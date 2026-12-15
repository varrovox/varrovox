import { mount } from 'svelte';
import './styles/tokens.css';
import './styles/base.css';
import App from './App.svelte';

// iOS 26 standalone PWAs exhibit two WebKit quirks when viewport-fit=cover is set:
// 1. A native top progressive blur/dark scrim extends ~30px below safe-area-inset-top
//    over fixed/sticky top bars (`html.ios-standalone` pushes top bars below it).
// 2. The native WKWebView itself can clip ~47-62pt above the physical bottom edge;
//    never force fixed shells taller than `inset: 0` (WKWebView hard-clips them and
//    flickers), and instead suppress duplicate `env(safe-area-inset-bottom)` padding
//    when that native bottom band is already present (`html.ios-standalone-clipped`).
function initIOSStandaloneTweaks() {
  const ua = navigator.userAgent;
  const isIOS =
    /iPad|iPhone|iPod/.test(ua) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
  const isIPhone = /iPhone|iPod/.test(ua);
  const isStandalone =
    window.matchMedia('(display-mode: standalone)').matches ||
    (window.navigator as any).standalone === true;
  if (!isIOS || !isStandalone) return;

  document.documentElement.classList.add('ios-standalone');

  if (!isIPhone) return;

  const syncClipped = () => {
    const landscape = window.matchMedia('(orientation: landscape)').matches;
    const expectedH = landscape
      ? Math.min(window.screen.width, window.screen.height)
      : Math.max(window.screen.width, window.screen.height);

    const viewH = Math.min(window.innerHeight, document.documentElement.clientHeight || window.innerHeight);
    const vvH = window.visualViewport?.height ?? viewH;
    const keyboardOpen = expectedH - vvH > 120;
    const gap = expectedH - viewH;

    document.documentElement.classList.toggle(
      'ios-standalone-clipped',
      !keyboardOpen && gap >= 24 && gap <= 100
    );
  };

  syncClipped();
  window.addEventListener('resize', syncClipped);
  window.addEventListener('orientationchange', () => setTimeout(syncClipped, 150));
}

initIOSStandaloneTweaks();

if ('serviceWorker' in navigator) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/sw.js').catch(() => {});
  });
}

mount(App, { target: document.getElementById('app')! });
