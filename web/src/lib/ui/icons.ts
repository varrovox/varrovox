export const ICON_NAMES = [
  'library',
  'series',
  'authors',
  'collections',
  'search',
  'sliders',
  'chevron-down',
  'arrow-left',
  'play',
  'pause',
  'headphones',
  'check',
  'clock',
  'download',
  'x',
  'narrator',
  'plus',
  'folder',
  'activity',
  'device',
  'wifi-off',
  'refresh',
  'server',
  'install',
  'request',
  'organize',
  'upload',
  'sort',
  'arrow-right',
  'arrow-up',
  'arrow-down',
  'more',
  'trash',
  'skip-back',
  'skip-forward',
  'rewind',
  'fast-forward',
  'list',
  'moon',
  'gauge',
  'bookmark',
  'bookmark-filled',
  'flag',
  'pencil',
  'undo',
  'chevron-left',
  'chevron-right',
  'highlighter',
  'external',
  'copy',
  'share',
  'key',
  'lock',
  'log-out',
] as const;

export type IconName = (typeof ICON_NAMES)[number];

export interface IconShape {
  tag: 'path' | 'circle' | 'rect' | 'polygon';
  attrs: Record<string, string>;
}

/**
 * Single unified 24x24 icon set drawn at stroke-width 1.75 (round caps/joins).
 * Mirrors the approved Quiet Shelf prototype sprite.
 */
export const ICON_SHAPES: Record<IconName, readonly IconShape[]> = {
  library: [
    { tag: 'path', attrs: { d: 'M4 19.5V5a1.5 1.5 0 0 1 1.5-1.5H19v15H5.5A1.5 1.5 0 0 0 4 20Z' } },
    { tag: 'path', attrs: { d: 'M4 19.5A1.5 1.5 0 0 0 5.5 21H19' } },
  ],
  series: [
    { tag: 'path', attrs: { d: 'M12 3 3 7.5 12 12l9-4.5Z' } },
    { tag: 'path', attrs: { d: 'm3 12 9 4.5 9-4.5' } },
    { tag: 'path', attrs: { d: 'm3 16.5 9 4.5 9-4.5' } },
  ],
  authors: [
    { tag: 'circle', attrs: { cx: '12', cy: '8', r: '4' } },
    { tag: 'path', attrs: { d: 'M5 20a7 7 0 0 1 14 0' } },
  ],
  collections: [
    { tag: 'path', attrs: { d: 'M6 4h12a1 1 0 0 1 1 1v15l-7-4-7 4V5a1 1 0 0 1 1-1Z' } },
  ],
  search: [
    { tag: 'circle', attrs: { cx: '11', cy: '11', r: '7' } },
    { tag: 'path', attrs: { d: 'm20 20-3.5-3.5' } },
  ],
  sliders: [
    { tag: 'path', attrs: { d: 'M4 7h16' } },
    { tag: 'path', attrs: { d: 'M4 17h16' } },
    { tag: 'circle', attrs: { cx: '9', cy: '7', r: '2', fill: 'var(--icon-cutout, var(--color-bg))' } },
    { tag: 'circle', attrs: { cx: '15', cy: '17', r: '2', fill: 'var(--icon-cutout, var(--color-bg))' } },
  ],
  'chevron-down': [
    { tag: 'path', attrs: { d: 'm6 9 6 6 6-6' } },
  ],
  'arrow-left': [
    { tag: 'path', attrs: { d: 'M19 12H5' } },
    { tag: 'path', attrs: { d: 'm11 6-6 6 6 6' } },
  ],
  play: [
    { tag: 'polygon', attrs: { points: '7 4.5 19 12 7 19.5 7 4.5' } },
  ],
  pause: [
    { tag: 'path', attrs: { d: 'M9 5v14' } },
    { tag: 'path', attrs: { d: 'M15 5v14' } },
  ],
  headphones: [
    { tag: 'path', attrs: { d: 'M4 15v-3a8 8 0 0 1 16 0v3' } },
    { tag: 'rect', attrs: { x: '4', y: '14', width: '3.5', height: '6', rx: '1.5' } },
    { tag: 'rect', attrs: { x: '16.5', y: '14', width: '3.5', height: '6', rx: '1.5' } },
  ],
  check: [
    { tag: 'path', attrs: { d: 'm5 12.5 4.5 4.5L19 7.5' } },
  ],
  clock: [
    { tag: 'circle', attrs: { cx: '12', cy: '12', r: '8.5' } },
    { tag: 'path', attrs: { d: 'M12 7.5V12l3 2' } },
  ],
  download: [
    { tag: 'path', attrs: { d: 'M12 4v11' } },
    { tag: 'path', attrs: { d: 'm7.5 11.5 4.5 4.5 4.5-4.5' } },
    { tag: 'path', attrs: { d: 'M5 19.5h14' } },
  ],
  x: [
    { tag: 'path', attrs: { d: 'M6 6l12 12' } },
    { tag: 'path', attrs: { d: 'M18 6 6 18' } },
  ],
  narrator: [
    { tag: 'path', attrs: { d: 'M6 10v4' } },
    { tag: 'path', attrs: { d: 'M12 5v14' } },
    { tag: 'path', attrs: { d: 'M18 8v8' } },
  ],
  plus: [
    { tag: 'path', attrs: { d: 'M12 5v14' } },
    { tag: 'path', attrs: { d: 'M5 12h14' } },
  ],
  folder: [
    { tag: 'path', attrs: { d: 'M3.5 6.5h6l2 2h9a1 1 0 0 1 1 1v8a1 1 0 0 1-1 1h-17a1 1 0 0 1-1-1v-10a1 1 0 0 1 1-1Z' } },
  ],
  activity: [
    { tag: 'path', attrs: { d: 'M3 12h4l2.5-6 4 12 2.5-6H21' } },
  ],
  device: [
    { tag: 'rect', attrs: { x: '6', y: '3.5', width: '12', height: '17', rx: '2' } },
    { tag: 'path', attrs: { d: 'M10.5 17.5h3' } },
  ],
  'wifi-off': [
    { tag: 'path', attrs: { d: 'M3 3l18 18' } },
    { tag: 'path', attrs: { d: 'M8.5 16.5a5 5 0 0 1 7 0' } },
    { tag: 'path', attrs: { d: 'M5 13a10 10 0 0 1 5.2-2.7' } },
    { tag: 'path', attrs: { d: 'M15.4 10.6A10 10 0 0 1 19 13' } },
    { tag: 'path', attrs: { d: 'M12 19.5h.01' } },
  ],
  refresh: [
    { tag: 'path', attrs: { d: 'M20 11a8 8 0 0 0-14.6-4.5' } },
    { tag: 'path', attrs: { d: 'M5 3.5v3.5h3.5' } },
    { tag: 'path', attrs: { d: 'M4 13a8 8 0 0 0 14.6 4.5' } },
    { tag: 'path', attrs: { d: 'M19 20.5V17h-3.5' } },
  ],
  server: [
    { tag: 'rect', attrs: { x: '3.5', y: '4.5', width: '17', height: '6', rx: '1.5' } },
    { tag: 'rect', attrs: { x: '3.5', y: '13.5', width: '17', height: '6', rx: '1.5' } },
    { tag: 'path', attrs: { d: 'M7 7.5h.01' } },
    { tag: 'path', attrs: { d: 'M7 16.5h.01' } },
  ],
  install: [
    { tag: 'rect', attrs: { x: '4', y: '4', width: '16', height: '16', rx: '3.5' } },
    { tag: 'path', attrs: { d: 'M12 8.5v7' } },
    { tag: 'path', attrs: { d: 'M8.5 12h7' } },
  ],
  request: [
    { tag: 'path', attrs: { d: 'M4 13.5V6a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v7.5' } },
    { tag: 'path', attrs: { d: 'M4 13.5h4.5l1.5 2.5h4l1.5-2.5H20V18a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-4.5Z' } },
  ],
  organize: [
    { tag: 'path', attrs: { d: 'M12.5 3.5H6a2 2 0 0 0-2 2v6.5l8.8 8.8a1.8 1.8 0 0 0 2.5 0l5.5-5.5a1.8 1.8 0 0 0 0-2.5L12.5 3.5Z' } },
    { tag: 'path', attrs: { d: 'M8.5 8.5h.01' } },
  ],
  upload: [
    { tag: 'path', attrs: { d: 'M12 15.5V4.5' } },
    { tag: 'path', attrs: { d: 'm7.5 9 4.5-4.5L16.5 9' } },
    { tag: 'path', attrs: { d: 'M5 19.5h14' } },
  ],
  sort: [
    { tag: 'path', attrs: { d: 'M4 6h16' } },
    { tag: 'path', attrs: { d: 'M7 12h10' } },
    { tag: 'path', attrs: { d: 'M10 18h4' } },
  ],
  'arrow-right': [
    { tag: 'path', attrs: { d: 'M5 12h14' } },
    { tag: 'path', attrs: { d: 'm13 6 6 6-6 6' } },
  ],
  'arrow-up': [
    { tag: 'path', attrs: { d: 'M12 19V5' } },
    { tag: 'path', attrs: { d: 'm6 11 6-6 6 6' } },
  ],
  'arrow-down': [
    { tag: 'path', attrs: { d: 'M12 5v14' } },
    { tag: 'path', attrs: { d: 'm6 13 6 6 6-6' } },
  ],
  more: [
    { tag: 'circle', attrs: { cx: '6', cy: '12', r: '1.25' } },
    { tag: 'circle', attrs: { cx: '12', cy: '12', r: '1.25' } },
    { tag: 'circle', attrs: { cx: '18', cy: '12', r: '1.25' } },
  ],
  trash: [
    { tag: 'path', attrs: { d: 'M4.5 7h15' } },
    { tag: 'path', attrs: { d: 'M9 7V5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2' } },
    { tag: 'path', attrs: { d: 'M6.5 7 7.5 19a1.5 1.5 0 0 0 1.5 1.4h6a1.5 1.5 0 0 0 1.5-1.4L17.5 7' } },
  ],
  'skip-back': [
    { tag: 'path', attrs: { d: 'M6 5v14' } },
    { tag: 'polygon', attrs: { points: '18 5.5 10 12 18 18.5 18 5.5' } },
  ],
  'skip-forward': [
    { tag: 'polygon', attrs: { points: '6 5.5 14 12 6 18.5 6 5.5' } },
    { tag: 'path', attrs: { d: 'M18 5v14' } },
  ],
  rewind: [
    { tag: 'path', attrs: { d: 'M4.5 12a7.5 7.5 0 1 0 2.2-5.3L4.5 9' } },
    { tag: 'path', attrs: { d: 'M4.5 4.5V9H9' } },
  ],
  'fast-forward': [
    { tag: 'path', attrs: { d: 'M19.5 12a7.5 7.5 0 1 1-2.2-5.3L19.5 9' } },
    { tag: 'path', attrs: { d: 'M19.5 4.5V9H15' } },
  ],
  list: [
    { tag: 'path', attrs: { d: 'M4.5 7h.01' } },
    { tag: 'path', attrs: { d: 'M8.5 7H20' } },
    { tag: 'path', attrs: { d: 'M4.5 12h.01' } },
    { tag: 'path', attrs: { d: 'M8.5 12H20' } },
    { tag: 'path', attrs: { d: 'M4.5 17h.01' } },
    { tag: 'path', attrs: { d: 'M8.5 17H20' } },
  ],
  moon: [
    { tag: 'path', attrs: { d: 'M20 14.5A8 8 0 0 1 9.5 4a8.5 8.5 0 1 0 10.5 10.5Z' } },
  ],
  gauge: [
    { tag: 'path', attrs: { d: 'M4.5 17a7.5 7.5 0 1 1 15 0' } },
    { tag: 'path', attrs: { d: 'm12 14 3.5-3.5' } },
    { tag: 'circle', attrs: { cx: '12', cy: '14', r: '1.25' } },
  ],
  bookmark: [
    { tag: 'path', attrs: { d: 'M6 4h12a1 1 0 0 1 1 1v15l-7-4-7 4V5a1 1 0 0 1 1-1Z' } },
  ],
  'bookmark-filled': [
    { tag: 'path', attrs: { d: 'M6 4h12a1 1 0 0 1 1 1v15l-7-4-7 4V5a1 1 0 0 1 1-1Z', fill: 'currentColor' } },
  ],
  flag: [
    { tag: 'path', attrs: { d: 'M5 20.5v-16' } },
    { tag: 'path', attrs: { d: 'M5 5.5h12.5l-2 4.5 2 4.5H5' } },
  ],
  pencil: [
    { tag: 'path', attrs: { d: 'M16.5 4.5a2.1 2.1 0 0 1 3 3L8.5 18.5 4 20l1.5-4.5Z' } },
  ],
  undo: [
    { tag: 'path', attrs: { d: 'M9 14 4 9l5-5' } },
    { tag: 'path', attrs: { d: 'M4 9h10.5a5.5 5.5 0 0 1 0 11H11' } },
  ],
  'chevron-left': [
    { tag: 'path', attrs: { d: 'm15 6-6 6 6 6' } },
  ],
  'chevron-right': [
    { tag: 'path', attrs: { d: 'm9 6 6 6-6 6' } },
  ],
  highlighter: [
    { tag: 'path', attrs: { d: 'm9 11-5 5v3h7l5-5' } },
    { tag: 'path', attrs: { d: 'm20 10-4-4-7 7 4 4Z' } },
  ],
  external: [
    { tag: 'path', attrs: { d: 'M14 4.5h5.5V10' } },
    { tag: 'path', attrs: { d: 'M10 14 19.5 4.5' } },
    { tag: 'path', attrs: { d: 'M18 13.5V18a1.5 1.5 0 0 1-1.5 1.5h-10A1.5 1.5 0 0 1 5 18V8A1.5 1.5 0 0 1 6.5 6.5H11' } },
  ],
  copy: [
    { tag: 'rect', attrs: { x: '9', y: '9', width: '11', height: '11', rx: '2' } },
    { tag: 'path', attrs: { d: 'M5.5 15H5a1.5 1.5 0 0 1-1.5-1.5V5A1.5 1.5 0 0 1 5 3.5h8.5A1.5 1.5 0 0 1 15 5v.5' } },
  ],
  share: [
    { tag: 'path', attrs: { d: 'M12 15V4' } },
    { tag: 'path', attrs: { d: 'm8 8 4-4 4 4' } },
    { tag: 'path', attrs: { d: 'M5 12v6.5A1.5 1.5 0 0 0 6.5 20h11a1.5 1.5 0 0 0 1.5-1.5V12' } },
  ],
  key: [
    { tag: 'circle', attrs: { cx: '8.5', cy: '15.5', r: '4' } },
    { tag: 'path', attrs: { d: 'm11.4 12.6 8.1-8.1' } },
    { tag: 'path', attrs: { d: 'm16.5 7.5 2.5 2.5' } },
    { tag: 'path', attrs: { d: 'm19 5 2 2' } },
  ],
  lock: [
    { tag: 'rect', attrs: { x: '5', y: '11', width: '14', height: '9.5', rx: '2' } },
    { tag: 'path', attrs: { d: 'M8.5 11V8a3.5 3.5 0 0 1 7 0v3' } },
  ],
  'log-out': [
    { tag: 'path', attrs: { d: 'M10 4.5H6a1.5 1.5 0 0 0-1.5 1.5v12A1.5 1.5 0 0 0 6 19.5h4' } },
    { tag: 'path', attrs: { d: 'm15 8 4.5 4-4.5 4' } },
    { tag: 'path', attrs: { d: 'M19.5 12H10' } },
  ],
};
