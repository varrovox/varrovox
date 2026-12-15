<script lang="ts">
  let { size = 20 }: { size?: number } = $props();
</script>

<svg
  viewBox="0 0 64 64"
  width={size}
  height={size}
  fill="none"
  aria-hidden="true"
>
  <path
    d="M 10.6 15.5 L 27.1 48.5"
    stroke="currentColor"
    stroke-width="7.6"
    stroke-linecap="round"
  />
  <rect x="32.7" y="23.2" width="6.6" height="27.1" rx="3.3" fill="var(--color-ink-secondary)" />
  <rect x="41.4" y="13.2" width="6.6" height="26.1" rx="3.3" fill="var(--color-ink-secondary)" />
  <rect x="50.1" y="15.7" width="6.6" height="12.6" rx="3.3" fill="var(--color-ink-secondary)" />
</svg>
