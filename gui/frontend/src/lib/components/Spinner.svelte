<script lang="ts">
  let { size = 18, label }: { size?: number; label?: string } = $props();
</script>

<svg
  class="spinner"
  width={size}
  height={size}
  viewBox="0 0 24 24"
  fill="none"
  role={label ? 'img' : undefined}
  aria-label={label}
  aria-hidden={label ? undefined : 'true'}
>
  <circle cx="12" cy="12" r="9" stroke="currentColor" stroke-opacity="0.22" stroke-width="3" />
  <path d="M21 12a9 9 0 00-9-9" stroke="currentColor" stroke-width="3" stroke-linecap="round" />
</svg>

<style>
  .spinner { flex: none; animation: spin var(--dur-spin) linear infinite; }
  @keyframes spin { to { transform: rotate(360deg); } }
</style>
