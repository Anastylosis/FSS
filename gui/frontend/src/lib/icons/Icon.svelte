<script lang="ts" module>
  // Hand-picked 24px stroke icons; one component keeps the set tree-shake free and tiny.
  const paths = {
    check: 'M5 12.5l4.5 4.5L19 7.5',
    'chevron-down': 'M6 9.5l6 6 6-6',
    'chevron-up': 'M6 14.5l6-6 6 6',
    'chevron-left': 'M14.5 6l-6 6 6 6',
    'chevron-right': 'M9.5 6l6 6-6 6',
    search: 'M10.5 17a6.5 6.5 0 100-13 6.5 6.5 0 000 13zM15.5 15.5L20 20',
    x: 'M6 6l12 12M18 6L6 18',
    plus: 'M12 5v14M5 12h14',
    library: 'M5 4v16M10 4v16M15.2 5.2l4.6 14.6M3 20h9',
    settings: 'M4 7h9M17 7h3M4 17h3M11 17h9M15 4.5v5M9 14.5v5',
    refresh: 'M19.5 12a7.5 7.5 0 11-2.4-5.5M19.5 4.5v4h-4',
    trash: 'M5 7h14M10 4h4M7 7l.8 12h8.4L17 7M10.5 10.5v5M13.5 10.5v5',
    undo: 'M9 8H15a4.5 4.5 0 010 9H8M9 4.5L5.5 8 9 11.5',
    info: 'M12 11v5.5M12 7.8v.1M12 21a9 9 0 100-18 9 9 0 000 18z',
    warning: 'M12 4L3 19.5h18L12 4zM12 10v4.5M12 17v.1',
    error: 'M12 21a9 9 0 100-18 9 9 0 000 18zM9 9l6 6M15 9l-6 6',
    'check-circle': 'M12 21a9 9 0 100-18 9 9 0 000 18zM8 12.3l2.8 2.8L16 9.8',
    sun: 'M12 16.5a4.5 4.5 0 100-9 4.5 4.5 0 000 9zM12 3v2M12 19v2M3 12h2M19 12h2M5.6 5.6L7 7M17 17l1.4 1.4M5.6 18.4L7 17M17 7l1.4-1.4',
    moon: 'M19.5 14.5A8 8 0 019.5 4.5a8 8 0 1010 10z',
    monitor: 'M4 5h16v11H4zM9 20h6M12 16v4',
    folder: 'M3.5 7a1.5 1.5 0 011.5-1.5h4l2 2.5h8A1.5 1.5 0 0120.5 9.5v8A1.5 1.5 0 0119 19H5a1.5 1.5 0 01-1.5-1.5V7z',
    download: 'M12 4v11M7.5 11L12 15.5 16.5 11M5 20h14',
    stop: 'M7 7h10v10H7z',
    pause: 'M9 6v12M15 6v12',
    link: 'M10 14a4 4 0 005.7 0l3-3a4 4 0 00-5.7-5.7l-1 1M14 10a4 4 0 00-5.7 0l-3 3A4 4 0 0011 18.7l1-1',
    dots: 'M6 12h.01M12 12h.01M18 12h.01'
  } as const;
  export type IconName = keyof typeof paths;
</script>

<script lang="ts">
  let { name, size = 20, label }: { name: IconName; size?: number; label?: string } = $props();
</script>

<svg
  width={size}
  height={size}
  viewBox="0 0 24 24"
  fill="none"
  stroke="currentColor"
  stroke-width="1.75"
  stroke-linecap="round"
  stroke-linejoin="round"
  role={label ? 'img' : undefined}
  aria-label={label}
  aria-hidden={label ? undefined : 'true'}
  focusable="false"
>
  <path d={paths[name]} />
</svg>

<style>
  svg { flex: none; display: block; }
</style>
