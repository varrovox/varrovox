import { mount } from 'svelte';
import './styles/tokens.css';
import './styles/base.css';
import { isIOS, isIPhone, isStandalone } from './lib/format';
import App from './App.svelte';

// iOS standalone PWA viewport invariants:
// - Top chrome (`TopBar`, reader `.r-top` + `.r-top-cap`) uses solid opaque
//   `position: fixed; top: 0` bars so iOS 26 WebKit's `fixedContainerEdges` activates a
//   top color-extension view and hides its native top progressive blur (`topScrollPocket`)
//   without needing extra top padding below `safe-area-inset-top`.
// - Face ID iPhones (`ios-standalone-homebar`) and Home-Indicator iPads
//   (`ios-standalone-ipad-homebar`) always have a bottom gesture zone even when iOS
//   auto-hides the indicator pill or briefly reports `safe-area-inset-bottom: 0`.
function initIOSStandaloneTweaks() {
  if (!isIOS() || !isStandalone()) return;

  document.documentElement.classList.add('ios-standalone');

  const longEdge = Math.max(window.screen.width, window.screen.height);
  if (isIPhone()) {
    const hasHomeIndicator =
      longEdge >= 812 || (window.devicePixelRatio >= 3 && longEdge >= 690 && longEdge !== 736);
    if (hasHomeIndicator) {
      document.documentElement.classList.add('ios-standalone-homebar');
    }
    return;
  }

  // Home-Indicator iPads (mini 6+, 10th gen+, Air 4+, Pro 11"/12.9"/13") all have longEdge >= 1133;
  // Touch ID iPads still on supported iOS (9th gen 1080, Air 3 1112, mini 5 1024) are <= 1112.
  if (longEdge >= 1133) {
    document.documentElement.classList.add('ios-standalone-ipad-homebar');
  }
}

initIOSStandaloneTweaks();

if ('serviceWorker' in navigator) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/sw.js').catch(() => {});
  });
}

mount(App, { target: document.getElementById('app')! });
