<script lang="ts">
  import { Icon } from '../lib/ui';
  import { handleNavLink, type ShelfTab } from '../lib/router';
  import { NAV_SECTIONS } from './TopBar.svelte';

  interface Props {
    activeSection: ShelfTab | null;
    onNavigate: (path: string) => void;
  }

  let { activeSection, onNavigate }: Props = $props();
</script>

<nav class="qs-tabbar" aria-label="Primary">
  <ul class="qs-tabbar-list">
    {#each NAV_SECTIONS as section (section.id)}
      <li class="qs-tabbar-item">
        <a
          href={section.href}
          class="qs-tab-link"
          aria-current={activeSection === section.id ? 'page' : undefined}
          onclick={(e) => handleNavLink(e, () => onNavigate(section.path))}
        >
          <Icon name={section.icon} size="lg" />
          <span class="qs-tab-label">{section.label}</span>
        </a>
      </li>
    {/each}
  </ul>
</nav>

<style>
  .qs-tabbar {
    position: sticky;
    bottom: 0;
    z-index: var(--z-chrome);
    flex-shrink: 0;
    background: var(--color-bg);
    border-top: var(--border-hairline) solid var(--color-line);
    padding-bottom: var(--safe-bottom);
    padding-left: env(safe-area-inset-left, 0px);
    padding-right: env(safe-area-inset-right, 0px);
  }

  .qs-tabbar-list {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .qs-tabbar-item {
    min-width: 0;
  }

  .qs-tab-link {
    position: relative;
    width: 100%;
    min-height: var(--tabbar-height);
    padding: var(--space-2) var(--space-1);
    color: var(--color-ink-tertiary);
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    text-decoration: none;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: color var(--duration-press) var(--ease-out);
  }

  :global(html.ios-standalone-homebar) .qs-tab-link,
  :global(html.ios-standalone-ipad-homebar) .qs-tab-link {
    padding: var(--space-2) var(--space-1) 0;
  }

  .qs-tab-link[aria-current='page'] {
    color: var(--color-ink);
    font-weight: var(--weight-semibold);
  }

  /* Inside-bar marker: sits strictly inside the top edge of the tab bar. */
  .qs-tab-link[aria-current='page']::before {
    content: '';
    position: absolute;
    top: 0;
    left: var(--space-4);
    right: var(--space-4);
    height: var(--border-indicator);
    background: var(--color-ink);
  }

  .qs-tab-link:active {
    color: var(--color-ink);
  }

  .qs-tab-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: calc(var(--focus-offset) * -1);
    border-radius: var(--radius-sm);
  }

  .qs-tab-label {
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @media (min-width: 960px) {
    .qs-tabbar {
      display: none;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .qs-tab-link:hover {
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .qs-tab-link {
      transition-duration: 0.01ms;
    }
  }
</style>
