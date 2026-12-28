<script lang="ts">
  interface Props {
    /** 0-100. Omit for indeterminate. */
    value?: number;
    label: string;
    /** Visible caption, e.g. "120 of 340 scenes". */
    detail?: string;
  }
  let { value, label, detail }: Props = $props();
  const pct = $derived(value === undefined ? undefined : Math.min(100, Math.max(0, value)));
</script>

<div class="progress">
  {#if detail}<p class="detail num">{detail}</p>{/if}
  <div
    class="track"
    class:indet={pct === undefined}
    role="progressbar"
    aria-label={label}
    aria-valuemin="0"
    aria-valuemax="100"
    aria-valuenow={pct}
  >
    <div class="fill" style:width={pct === undefined ? undefined : `${pct}%`}></div>
  </div>
</div>

<style>
  .progress { display: flex; flex-direction: column; gap: var(--space-2); min-width: 0; }
  .detail { font-size: var(--text-sm); color: var(--text-2); }
  .track { position: relative; height: 0.5rem; border-radius: var(--radius-pill); background: var(--surface-3); overflow: hidden; }
  .fill { height: 100%; border-radius: inherit; background: var(--accent); transition: width var(--dur-slow) var(--ease-out); }
  .indet .fill { position: absolute; width: 35%; animation: slide 1.4s ease-in-out infinite; }
  @keyframes slide { from { left: -35%; } to { left: 100%; } }
  @media (prefers-reduced-motion: reduce) {
    .indet .fill { animation: none; left: 0; width: 100%; opacity: 0.55; }
  }
</style>
